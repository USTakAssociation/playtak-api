package game

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/online"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/tak"
)

var (
	// ErrNotPlaying means the player isn't in this game, or it has ended.
	ErrNotPlaying = errors.New("not playing this game")
	// ErrTimeout means the game didn't answer in time and the command was
	// cancelled without running.
	ErrTimeout = errors.New("game did not respond")
	// ErrOutcomeUnknown means the command started but didn't finish in time:
	// it may or may not have taken effect.
	ErrOutcomeUnknown = errors.New("game did not finish the command in time")
	// ErrNoOpenOffer means there's no draw offer or undo request to
	// withdraw or decline.
	ErrNoOpenOffer = errors.New("No open offer")
	// ErrNoFlatten means a move marked as flattening a wall doesn't.
	ErrNoFlatten = errors.New("That move doesn't flatten a wall")
	// ErrNothingToUndo means no ply has been played.
	ErrNothingToUndo = errors.New("nothing to undo")
	// ErrCantObserve means the game can't be observed: it's gone, it's the
	// observer's own, or their client can't display it.
	ErrCantObserve = errors.New("game can't be observed")
	// ErrOwnGame: a player can't observe a game they play in.
	ErrOwnGame = errors.New("You play in this game: attach to it instead")
	// ErrIncompatible: the client is too old to display the game.
	ErrIncompatible = errors.New("Your client can't display that game")
	// ErrClockNotStarted means time can't be given before the first ply.
	ErrClockNotStarted = errors.New("The clock has not started")
)

const (
	// botFirstMoveLimit is the most a human playing white against a bot may
	// take over their first move before the bot is awarded the game, so bots
	// aren't held up. A game with less starting time uses that instead.
	botFirstMoveLimit = 5 * time.Minute
)

// seat is one side of the board. Players are identified by name because a
// registered player who disconnects gets a new *online.Player on return.
type seat struct {
	name   string
	player *online.Player
	// attached are the player's connections that get the game's events.
	attached  map[Listener]struct{}
	connected bool // false while the player is away; see Game.away
	away      int  // counts times away, so a stale abandon timer can tell
}

// Game is a game in progress. All of its state is owned by its goroutine;
// other goroutines interact with it only through its methods.
type Game struct {
	info    protocol.GameInfo
	manager *Manager
	inbox   chan func()
	done    chan struct{} // closed when the goroutine exits

	// Owned by the goroutine.
	engine *tak.Game
	clock  *clock
	seats  [2]*seat
	over   bool

	timeout    timer // fires when the player to move runs out of time
	timeoutGen int   // bumped whenever the timeout is reset, so a stale one can tell
	botTimer   timer // see botFirstMoveLimit; nil when it doesn't apply

	undoAsked   [2]bool      // by color; at most one is set
	drawOffered [2]bool      // by color; at most one is set
	lastGift    [2]time.Time // when each color last gave time

	observers map[Listener]struct{}
}

func newGame(m *Manager, info protocol.GameInfo, white, black *online.Player) *Game {
	return &Game{
		info:      info,
		manager:   m,
		inbox:     make(chan func(), 16),
		done:      make(chan struct{}),
		engine:    tak.New(tak.Settings{Size: info.Size, Pieces: info.Pieces, Capstones: info.Capstones, Komi: info.Komi, Opening: info.Opening}),
		clock:     newClock(info.GameSettings),
		observers: make(map[Listener]struct{}),
		seats: [2]*seat{
			{name: white.Name, player: white, attached: map[Listener]struct{}{}, connected: true},
			{name: black.Name, player: black, attached: map[Listener]struct{}{}, connected: true},
		},
	}
}

// start arms the timer that frees a bot playing black whose opponent never
// makes the first move. It runs before the goroutine starts.
func (g *Game) start() {
	if !g.seats[tak.Black].player.IsBot() {
		return
	}
	limit := botFirstMoveLimit
	if t := time.Duration(g.info.Time) * time.Second; t > 0 && t < limit {
		limit = t
	}
	g.botTimer = g.manager.afterFunc(limit, func() {
		g.post(func() {
			// botTimer is cleared for good by the first move. Stop can't
			// recall a callback already running, and an undo can bring the
			// ply back to 0, so the ply alone isn't enough.
			if g.botTimer != nil && g.engine.Ply() == 0 {
				g.end(tak.Win(tak.Black), protocol.ReasonAbandon, "")
			}
		})
	})
}

// ID is the game's number, shared with the games DB.
func (g *Game) ID() int { return g.info.ID }

// Info describes the game for the game list.
func (g *Game) Info() protocol.GameInfo { return g.info }

func (g *Game) run() {
	defer close(g.done)
	for f := range g.inbox {
		f()
		if g.over {
			return
		}
	}
}

// Command states, so a command that timed out while queued never runs.
const (
	commandPending int32 = iota
	commandRunning
	commandCancelled
)

// do runs f on the game's goroutine and waits for it to finish.
func (g *Game) do(ctx context.Context, f func()) error {
	timeout := time.NewTimer(g.manager.config.CommandTimeout)
	defer timeout.Stop()
	var state atomic.Int32
	ran := make(chan struct{})
	run := func() {
		if !state.CompareAndSwap(commandPending, commandRunning) {
			return // cancelled while queued
		}
		f()
		close(ran)
	}
	select {
	case g.inbox <- run:
	case <-g.done:
		return ErrNotPlaying
	case <-ctx.Done():
		return ctx.Err()
	case <-timeout.C:
		g.manager.log.Error("game did not accept a command in time", "game", g.info.ID)
		return ErrTimeout
	}
	select {
	case <-ran:
		return nil
	case <-g.done:
		// The game ended. f may have been what ended it, or may never run.
		select {
		case <-ran:
			return nil
		default:
			return ErrNotPlaying
		}
	case <-timeout.C:
		if state.CompareAndSwap(commandPending, commandCancelled) {
			g.manager.log.Error("game did not start a command in time; cancelled", "game", g.info.ID)
			return ErrTimeout
		}
		g.manager.log.Error("game did not finish a command in time", "game", g.info.ID)
		return ErrOutcomeUnknown
	}
}

// post queues f to run on the game's goroutine without waiting, for timers.
func (g *Game) post(f func()) {
	select {
	case g.inbox <- f:
	case <-g.done:
	}
}

// Place plays a placement for the named player. A rule violation is
// returned as an error whose text explains it; ErrNotPlaying and ErrTimeout
// mean the move wasn't considered, and ErrOutcomeUnknown that it may have
// been.
func (g *Game) Place(ctx context.Context, name, square string, kind tak.Kind) error {
	parsedSquare, ok := tak.ParseSquare(square)
	if !ok {
		return tak.ErrOffBoard
	}
	return g.play(ctx, name, func(c tak.Color) error { return g.engine.Place(c, parsedSquare, kind) })
}

// Move plays a stack move for the named player. With flattens, the move
// must end on a wall, which the engine allows only if it flattens it.
func (g *Game) Move(ctx context.Context, name, from, to string, drops []int, flattens bool) error {
	f, ok1 := tak.ParseSquare(from)
	t, ok2 := tak.ParseSquare(to)
	if !ok1 || !ok2 {
		return tak.ErrOffBoard
	}
	return g.play(ctx, name, func(c tak.Color) error {
		if stack := g.engine.Stack(t); flattens && (len(stack) == 0 || stack[len(stack)-1].Kind != tak.Wall) {
			return ErrNoFlatten
		}
		return g.engine.Move(c, f, t, drops)
	})
}

func (g *Game) play(ctx context.Context, name string, apply func(tak.Color) error) error {
	return g.act(ctx, name, func(color tak.Color) error {
		if err := apply(color); err != nil {
			return err
		}
		if g.botTimer != nil {
			g.botTimer.Stop()
			g.botTimer = nil
		}
		g.undoAsked = [2]bool{} // a move withdraws any undo request, silently
		g.clock.moved(color, g.manager.now())
		g.sendAll(g.clock.event(g.info.ID))
		moves := g.engine.Moves()
		move := protocol.MovePlayed{GameID: g.info.ID, Move: moves[len(moves)-1].Text()}
		g.send(color.Opponent(), move)
		g.sendObservers(move)
		g.sendState(protocol.ChangeMove) // before the end, so the final move is seen
		if r := g.engine.Result(); r != tak.None {
			g.end(r, g.engine.Reason(), "")
			return nil
		}
		g.resetTimeout()
		return nil
	})
}

// Resign ends the game as a loss for the named player.
func (g *Game) Resign(ctx context.Context, name string) error {
	return g.lose(ctx, name, protocol.ReasonResign)
}

// lose ends the game as a loss for the named player, for reason.
func (g *Game) lose(ctx context.Context, name string, reason protocol.EndReason) error {
	return g.act(ctx, name, func(color tak.Color) error {
		g.end(tak.Win(color.Opponent()), reason, "")
		return nil
	})
}

// act runs f on the game's goroutine for the named player, first ending the
// game if the player to move has run out of time.
func (g *Game) act(ctx context.Context, name string, f func(tak.Color) error) error {
	var result error
	err := g.do(ctx, func() {
		color, ok := g.colorOf(name)
		if !ok || g.timeUp() {
			result = ErrNotPlaying
			return
		}
		result = f(color)
	})
	if err != nil {
		return err
	}
	return result
}

// timeUp ends the game if the player to move has run out of time.
func (g *Game) timeUp() bool {
	if !g.clock.started {
		return false
	}
	turn := g.engine.Turn()
	g.clock.sync(turn, g.manager.now())
	if g.clock.remaining[turn] > 0 {
		return false
	}
	g.sendAll(g.clock.event(g.info.ID))
	g.end(tak.Win(turn.Opponent()), protocol.ReasonTime, "")
	return true
}

// resetTimeout sets the out-of-time timer for the player to move, replacing any
// earlier one. A timer that fires early sets itself again.
func (g *Game) resetTimeout() {
	if g.timeout != nil {
		g.timeout.Stop()
	}
	g.timeoutGen++
	if g.over || !g.clock.started {
		return
	}
	gen := g.timeoutGen
	turn := g.engine.Turn()
	g.clock.sync(turn, g.manager.now())
	d := time.Duration(max(g.clock.remaining[turn], 0)) * time.Millisecond
	g.timeout = g.manager.afterFunc(d, func() {
		g.post(func() {
			if gen == g.timeoutGen && !g.timeUp() {
				g.resetTimeout()
			}
		})
	})
}

// TPS returns the position for a player in the game.
func (g *Game) TPS(ctx context.Context, name string) (string, error) {
	var tps string
	var result error
	err := g.do(ctx, func() {
		if _, ok := g.colorOf(name); !ok {
			result = ErrNotPlaying
			return
		}
		tps = g.engine.TPS()
	})
	if err != nil {
		return "", err
	}
	return tps, result
}

// SquareString returns one square's stack for a player in the game.
func (g *Game) SquareString(ctx context.Context, name, square string) (string, error) {
	parsedSquare, _ := tak.ParseSquare(square)
	var stack string
	var result error
	err := g.do(ctx, func() {
		if _, ok := g.colorOf(name); !ok {
			result = ErrNotPlaying
			return
		}
		stack = g.engine.SquareString(parsedSquare)
	})
	if err != nil {
		return "", err
	}
	return stack, result
}

// end finishes the game. quitter names a player who abandoned it, else "".
func (g *Game) end(result tak.Result, reason protocol.EndReason, quitter string) {
	g.over = true
	for _, t := range []timer{g.timeout, g.botTimer} {
		if t != nil {
			t.Stop()
		}
	}
	over := protocol.GameOver{GameID: g.info.ID, Result: result.String(), Reason: reason, Quitter: quitter}
	if c, ok := result.Winner(); ok {
		over.Winner = g.seats[c].name
	}
	// Saved before anyone hears of the end, so a rematch sent right after
	// game.over finds the result.
	g.manager.saveResult(g, g.notation(), result)
	// A quitter has nothing attached, so only the player who stayed and
	// the observers get it.
	g.sendAll(over)
	g.manager.finished(g)
}

// Attached reports whether l is attached to the game.
func (g *Game) Attached(ctx context.Context, l Listener) (bool, error) {
	attached := false
	err := g.do(ctx, func() {
		for _, s := range g.seats {
			if _, ok := s.attached[l]; ok {
				attached = true
			}
		}
	})
	return attached, err
}

// Plays reports whether the named player has a seat. Seats never change,
// so it's safe from any goroutine.
func (g *Game) Plays(name string) bool {
	_, ok := g.colorOf(name)
	return ok
}

func (g *Game) colorOf(name string) (tak.Color, bool) {
	for c, s := range g.seats {
		if s.name == name {
			return tak.Color(c), true
		}
	}
	return 0, false
}

// send delivers event to the connections attached to seat c.
func (g *Game) send(c tak.Color, event protocol.Event) {
	for l := range g.seats[c].attached {
		l.Send(event)
	}
}

// sendAll delivers event to both players and every observer.
func (g *Game) sendAll(event protocol.Event) {
	g.send(tak.White, event)
	g.send(tak.Black, event)
	g.sendObservers(event)
}

func protocolColor(c tak.Color) protocol.Color {
	if c == tak.White {
		return protocol.White
	}
	return protocol.Black
}

// notation is the moves so far as the games database stores them: text
// protocol moves, comma separated.
func (g *Game) notation() string {
	var moves []string
	for _, m := range g.engine.Moves() {
		moves = append(moves, m.Text())
	}
	return strings.Join(moves, ",")
}
