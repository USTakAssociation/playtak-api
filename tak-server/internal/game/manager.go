package game

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/games"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/online"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/seek"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/tak"
)

// Why a seek can't be accepted. A client that can't display the seek gets
// seek.ErrIncompatible.
var (
	// ErrCantAccept: the seek is gone, or it's the acceptor's own.
	ErrCantAccept = errors.New("seek can't be accepted")
	// ErrNotForYou: the seek is addressed to another player.
	ErrNotForYou = errors.New("seek is for another player")
	// ErrGamesInProgress: the acceptor or the creator is in a game, and
	// plays from a text connection, which shows one game at a time.
	ErrGamesInProgress = errors.New("a game is in progress")
	// ErrTournamentInProgress: the acceptor or the creator is in a
	// tournament game, which is played alone.
	ErrTournamentInProgress = errors.New("a player is in a tournament game")
	// ErrNoTournament: guests and bots can't play tournament games.
	ErrNoTournament = errors.New("Guests and bots can't play tournament games")
	// ErrAlreadyPlaying: the seek is one game per opponent, and the two
	// are already playing.
	ErrAlreadyPlaying = errors.New("already playing this opponent")
	// ErrDraining: the server is waiting for its games to end before a
	// restart, so no new ones start.
	ErrDraining = errors.New("Server restarting after current games end")
)

type Config struct {
	ReconnectTimeout           time.Duration
	TournamentReconnectTimeout time.Duration
	// CommandTimeout bounds how long a session waits for a game to answer.
	CommandTimeout time.Duration
	// AllowMultipleSessions relaxes the rules that keep a player's single
	// connection either playing or observing, never both.
	AllowMultipleSessions bool
}

type Store interface {
	Insert(ctx context.Context, r games.Row) (int, error)
}

type Ratings interface {
	Rating(ctx context.Context, playerID int, at time.Time) (int, error)
}

type ResultSaver interface {
	Save(r games.Result) error
}

// timer is a pending call scheduled by afterFunc.
type timer interface{ Stop() bool }

// Listener is a session that receives game list updates.
type Listener interface {
	Send(event protocol.Event)
	Level() int
	// JSON reports whether the listener speaks the JSON protocol: it can
	// be in several games and attaches to each.
	JSON() bool
}

// Manager tracks games in progress and which players are in them, and keeps
// listeners' game lists up to date. A JSON player can be in any number of
// games; a text connection plays one at a time.
type Manager struct {
	config  Config
	store   Store
	ratings Ratings
	results ResultSaver
	seeks   *seek.Manager
	players *online.Registry
	log     *slog.Logger
	now     func() time.Time
	// afterFunc runs f on its own goroutine after d; tests replace it.
	afterFunc func(d time.Duration, f func()) timer

	// announce keeps game list updates in the order of the changes they
	// report while mu is free during the broadcast. Taken before mu.
	announce  sync.Mutex
	mu        sync.Mutex
	games     map[int]*Game
	byPlayer  map[string]map[*Game]struct{} // each player's games in progress, by name
	joining   map[string]int                // games being created for each player
	joiningT  map[string]int                // of those, tournament games
	pairs     map[[2]string]int             // games being created for each pair of players
	posting   map[string]int                // players running IfIdle, who can't enter a game meanwhile
	posted    *sync.Cond                    // on mu; signalled when a player stops posting
	listeners map[Listener]struct{}
	observing map[Listener]map[*Game]struct{} // the games each session observes
	draining  bool                            // no new games: waiting to restart
}

func NewManager(config Config, store Store, ratings Ratings, results ResultSaver, seeks *seek.Manager, players *online.Registry, log *slog.Logger) *Manager {
	m := &Manager{
		config: config, store: store, ratings: ratings, results: results, seeks: seeks, players: players, log: log,
		now:       time.Now,
		afterFunc: func(d time.Duration, f func()) timer { return time.AfterFunc(d, f) },
		games:     make(map[int]*Game),
		byPlayer:  make(map[string]map[*Game]struct{}),
		joining:   make(map[string]int),
		joiningT:  make(map[string]int),
		pairs:     make(map[[2]string]int),
		posting:   make(map[string]int),
		listeners: make(map[Listener]struct{}),
		observing: make(map[Listener]map[*Game]struct{}),
	}
	m.posted = sync.NewCond(&m.mu)
	return m
}

// Subscribe starts sending game list updates to l, beginning with every
// current game it can display.
func (m *Manager) Subscribe(l Listener) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listeners[l] = struct{}{}
	m.sendListLocked(l)
}

func (m *Manager) Unsubscribe(l Listener) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.listeners, l)
}

// SendList sends l every current game it can display.
func (m *Manager) SendList(l Listener) {
	// After any broadcast in progress, so the list never shows a change
	// whose update is still to come.
	m.announce.Lock()
	defer m.announce.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sendListLocked(l)
}

// Rating is p's rating now, as a game starting now would record it; 0 for
// guests and unrated players.
func (m *Manager) Rating(ctx context.Context, p *online.Player) (int, error) {
	return m.ratings.Rating(ctx, p.ID, m.now())
}

// ForPlayer returns the named player's games in progress, oldest first.
func (m *Manager) ForPlayer(name string) []*Game {
	m.mu.Lock()
	defer m.mu.Unlock()
	games := slices.Collect(maps.Keys(m.byPlayer[name]))
	slices.SortFunc(games, func(a, b *Game) int { return a.ID() - b.ID() })
	return games
}

// busyLocked reports whether the named player is in a game or entering one.
func (m *Manager) busyLocked(name string) bool {
	return len(m.byPlayer[name]) > 0 || m.joining[name] > 0
}

// inTournamentLocked reports whether the named player is in a tournament
// game or entering one.
func (m *Manager) inTournamentLocked(name string) bool {
	if m.joiningT[name] > 0 {
		return true
	}
	for g := range m.byPlayer[name] {
		if g.info.Tournament {
			return true
		}
	}
	return false
}

// Forfeit ends the named player's games, if any, as losses for them
// because they were banned. It reports whether there was a game.
func (m *Manager) Forfeit(ctx context.Context, name string) (bool, error) {
	games := m.ForPlayer(name)
	for _, g := range games {
		if err := g.lose(ctx, name, protocol.ReasonBan); err != nil && !errors.Is(err, ErrNotPlaying) {
			return true, err
		}
	}
	return len(games) > 0, nil
}

// IfIdle runs f, and reports true, only if the named player isn't in or
// joining a game. The player can't enter a game while f runs, so they can't
// post a seek at the moment they enter one.
func (m *Manager) IfIdle(name string, f func()) bool { return m.unless(name, m.busyLocked, f) }

// IfNoTournament runs f, and reports true, only if the named player isn't
// in or joining a tournament game, during which they can't post seeks.
func (m *Manager) IfNoTournament(name string, f func()) bool {
	return m.unless(name, m.inTournamentLocked, f)
}

// unless runs f, and reports true, only if busy is false for the named
// player. The player can't enter a game while f runs.
func (m *Manager) unless(name string, busy func(string) bool, f func()) bool {
	m.mu.Lock()
	if busy(name) {
		m.mu.Unlock()
		return false
	}
	m.posting[name]++
	m.mu.Unlock()
	// Without the lock: f may broadcast to every session.
	defer func() {
		m.mu.Lock()
		if m.posting[name]--; m.posting[name] == 0 {
			delete(m.posting, name)
			m.posted.Broadcast()
		}
		m.mu.Unlock()
	}()
	f()
	return true
}

// Accept starts a game from seek seekID for acceptor, who sent the command
// from session from.
func (m *Manager) Accept(ctx context.Context, acceptor *online.Player, from Listener, seekID int) (*Game, error) {
	openSeek, ok := m.seeks.Get(seekID)
	var creator *online.Player
	if ok {
		creator = m.players.Lookup(openSeek.Creator)
	}
	switch {
	case !ok || creator == nil || seek.Listener(from) == openSeek.Owner || creator.Name == acceptor.Name:
		return nil, ErrCantAccept
	case openSeek.Opponent != "" && !strings.EqualFold(openSeek.Opponent, acceptor.Name):
		return nil, ErrNotForYou
	case from.Level() < openSeek.RequiredLevel():
		return nil, seek.ErrIncompatible
	case openSeek.Tournament && (acceptor.Guest || acceptor.IsBot()):
		return nil, ErrNoTournament
	}
	tournament := openSeek.Tournament
	// Reserve both players atomically, without touching the database, so no
	// player on a text connection ends up in two games or posts a seek while
	// entering one. Checked by player, not just by connection: a player can
	// post from one connection and accept from another.
	m.mu.Lock()
	// A post in progress is waited for, not refused: the acceptor may have
	// been sent the seek by that post's own broadcast. A post is short (its
	// sends never block), and a replaced seek then fails Remove below.
	for m.posting[acceptor.Name] > 0 || m.posting[creator.Name] > 0 {
		m.posted.Wait()
	}
	if m.draining {
		m.mu.Unlock()
		return nil, ErrDraining
	}
	if m.inTournamentLocked(acceptor.Name) || m.inTournamentLocked(creator.Name) {
		m.mu.Unlock()
		return nil, ErrTournamentInProgress
	}
	pair := pairOf(acceptor.Name, creator.Name)
	if openSeek.OneGamePerOpponent {
		// A game still being created for the pair counts too.
		if m.pairs[pair] > 0 {
			m.mu.Unlock()
			return nil, ErrAlreadyPlaying
		}
		for g := range m.byPlayer[acceptor.Name] {
			if g.Plays(creator.Name) {
				m.mu.Unlock()
				return nil, ErrAlreadyPlaying
			}
		}
	}
	// A text connection shows one game; a tournament game is played alone.
	acceptorAlone := tournament || !from.JSON()
	creatorAlone := tournament || !openSeek.Owner.JSON()
	for name, alone := range map[string]bool{acceptor.Name: acceptorAlone, creator.Name: creatorAlone} {
		if alone && m.busyLocked(name) {
			m.mu.Unlock()
			return nil, fmt.Errorf("%w: %s has a game in progress", ErrGamesInProgress, name)
		}
	}
	for _, name := range []string{acceptor.Name, creator.Name} {
		m.joining[name]++
		if tournament {
			m.joiningT[name]++
		}
	}
	m.pairs[pair]++
	m.mu.Unlock()
	// Taking the seek is what stops it being accepted twice; it may have
	// been cancelled since Get. Outside the lock: it broadcasts.
	if !m.seeks.Remove(seekID) {
		m.unreserve(tournament, acceptor.Name, creator.Name)
		return nil, ErrCantAccept
	}
	if tournament {
		// No other seeks during a tournament game. Posting new ones is
		// refused from the reservation above on.
		m.seeks.RemoveCreator(acceptor.Name)
		m.seeks.RemoveCreator(creator.Name)
	}
	for _, player := range []*online.Player{acceptor, creator} {
		for _, c := range player.Clients() {
			m.seeks.Cancel(c)
			// single-session: a player's only text connection stops
			// observing when they start playing; the client shows a single
			// board.
			if l, ok := c.(Listener); ok && !m.config.AllowMultipleSessions && !c.JSON() {
				m.UnobserveAll(l)
			}
		}
	}

	game, err := m.create(ctx, openSeek, acceptor, creator)
	if err != nil {
		m.unreserve(tournament, acceptor.Name, creator.Name)
		// The seek is already gone, so both sides are told why. A Notice,
		// unlike a ServerMessage, reaches JSON clients too; text gets the
		// same Message line either way.
		message := protocol.Notice{Text: "Could not start the game. Please try again."}
		from.Send(message)
		if openSeek.Owner != seek.Listener(from) {
			openSeek.Owner.Send(message)
		}
		return nil, err
	}

	m.change(protocol.GameListAdded{Game: game.info}, func() {
		m.games[game.ID()] = game
		m.unpairLocked(pair)
		for _, name := range []string{acceptor.Name, creator.Name} {
			m.unreserveLocked(tournament, name)
			if m.byPlayer[name] == nil {
				m.byPlayer[name] = make(map[*Game]struct{})
			}
			m.byPlayer[name][game] = struct{}{}
		}
		// A registered player who logged in again during setup has a new
		// Player; login couldn't resume the game, which wasn't findable yet.
		// From here on it is, and login resumes it itself.
		for _, s := range game.seats {
			if current := m.players.Lookup(s.name); current != nil {
				s.player = current
			}
		}
	})
	// Text connections follow the game from the start, and so do the JSON
	// connections that accepted and posted the seek, if still open. The
	// players' other JSON connections attach themselves once session.games
	// tells them. Nothing reads the seats until run.
	acting := map[Listener]bool{from: true, Listener(openSeek.Owner): true}
	for _, s := range game.seats {
		for _, c := range s.player.Clients() {
			if l, ok := c.(Listener); ok && (!c.JSON() || acting[l]) {
				s.attached[l] = struct{}{}
			}
		}
	}
	m.sendGames(game)

	game.send(tak.White, protocol.GameStarted{Game: game.info, Color: protocol.White})
	game.send(tak.Black, protocol.GameStarted{Game: game.info, Color: protocol.Black})
	for c, s := range game.seats {
		for l := range s.attached {
			if l.JSON() {
				game.sendStart(l, protocolColor(tak.Color(c)))
			}
		}
	}
	game.start()
	// A player whose connections closed while the game was being set up,
	// when it couldn't be found to report it, is away. Called directly, not
	// posted: nothing reads the inbox until run starts.
	game.away(tak.White)
	game.away(tak.Black)
	go game.run()
	return game, nil
}

// Drain stops new games from starting (on) or lets them start again, so a
// deploy can wait for the games in progress to end. It reports whether
// that changed anything.
func (m *Manager) Drain(on bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	changed := m.draining != on
	m.draining = on
	return changed
}

// Draining reports whether new games are refused.
func (m *Manager) Draining() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.draining
}

// InProgress counts the games in progress, including ones being set up.
func (m *Manager) InProgress() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	starting := 0
	for _, n := range m.joining {
		starting += n
	}
	return len(m.games) + starting/2 // each game being set up reserves two players
}

// unreserve releases the reservation of a game between two players that
// won't be created.
func (m *Manager) unreserve(tournament bool, acceptor, creator string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.unpairLocked(pairOf(acceptor, creator))
	m.unreserveLocked(tournament, acceptor)
	m.unreserveLocked(tournament, creator)
}

func (m *Manager) unpairLocked(pair [2]string) {
	if m.pairs[pair]--; m.pairs[pair] <= 0 {
		delete(m.pairs, pair)
	}
}

// pairOf is the same key for two players whichever is first.
func pairOf(a, b string) [2]string {
	if a > b {
		a, b = b, a
	}
	return [2]string{a, b}
}

func (m *Manager) unreserveLocked(tournament bool, name string) {
	if m.joining[name]--; m.joining[name] <= 0 {
		delete(m.joining, name)
	}
	if tournament {
		if m.joiningT[name]--; m.joiningT[name] <= 0 {
			delete(m.joiningT, name)
		}
	}
}

// create records the game in the database and builds it.
func (m *Manager) create(ctx context.Context, openSeek seek.Seek, acceptor, creator *online.Player) (*Game, error) {
	white, black := acceptor, creator
	switch openSeek.Color {
	case protocol.White:
		white, black = creator, acceptor
	case protocol.AnyColor:
		if rand.IntN(2) == 0 {
			white, black = creator, acceptor
		}
	}
	start := m.now()
	ratingWhite, err := m.ratings.Rating(ctx, white.ID, start)
	if err != nil {
		return nil, err
	}
	ratingBlack, err := m.ratings.Rating(ctx, black.ID, start)
	if err != nil {
		return nil, err
	}
	settings := openSeek.GameSettings
	id, err := m.store.Insert(ctx, games.Row{
		Date: start, Size: settings.Size, White: white.Name, Black: black.Name, Time: settings.Time, Increment: settings.Increment,
		RatingWhite: ratingWhite, RatingBlack: ratingBlack, Unrated: settings.Unrated, Tournament: settings.Tournament,
		Komi: settings.Komi, Pieces: settings.Pieces, Capstones: settings.Capstones, ExtraTimeAmount: settings.ExtraTimeAmount,
		ExtraTimeTrigger: settings.ExtraTimeTrigger, IncrementScales: settings.IncrementScales, Opening: settings.Opening.PTN(),
	})
	if err != nil {
		m.log.Error("could not record new game", "white", white.Name, "black", black.Name, "err", err)
		return nil, err
	}
	info := protocol.GameInfo{
		ID: id, White: white.Name, Black: black.Name, WhiteBot: white.IsBot(), BlackBot: black.IsBot(),
		WhiteRating: ratingWhite, BlackRating: ratingBlack, GameSettings: settings,
		PlayerUnrated: white.IsUnrated() || black.IsUnrated(),
	}
	m.log.Info("game started", "game", id, "white", white.Name, "black", black.Name)
	return newGame(m, info, white, black), nil
}

// saveResult records a game's result. It runs on the game's goroutine.
func (m *Manager) saveResult(game *Game, notation string, result tak.Result) {
	m.log.Info("game over", "game", game.ID(), "result", result.String())
	if err := m.results.Save(games.Result{ID: game.ID(), Notation: notation, Result: result.String()}); err != nil {
		m.log.Error("could not save game result", "game", game.ID(), "notation", notation, "result", result.String(), "err", err)
	}
}

// finished removes a game that has ended. It runs on the game's goroutine.
func (m *Manager) finished(game *Game) {
	m.change(protocol.GameListRemoved{Game: game.info}, func() {
		delete(m.games, game.ID())
		for _, s := range game.seats {
			delete(m.byPlayer[s.name], game)
			if len(m.byPlayer[s.name]) == 0 {
				delete(m.byPlayer, s.name)
			}
		}
		for o := range game.observers {
			m.dropObservingLocked(o, game)
		}
	})

	m.sendGames(game)
}

// sendGames tells every connection of both players their games in
// progress, after game started or ended.
func (m *Manager) sendGames(game *Game) {
	for _, s := range game.seats {
		if p := m.players.Lookup(s.name); p != nil {
			p.Send(protocol.PlayerGames{Games: m.GamesOf(s.name)})
		}
	}
}

// GamesOf returns the IDs of the named player's games in progress.
func (m *Manager) GamesOf(name string) []int {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]int, 0, len(m.byPlayer[name]))
	for g := range m.byPlayer[name] {
		ids = append(ids, g.ID())
	}
	slices.Sort(ids)
	return ids
}

// Game returns the game in progress with id, or nil.
func (m *Manager) Game(id int) *Game {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.games[id]
}

// Observe starts sending game id's events to session l, after the game so
// far. The named player logged in on l can't observe their own game, a game
// their client can't display, or (single-session) any game while playing.
func (m *Manager) Observe(ctx context.Context, name string, l Listener, id int) error {
	m.mu.Lock()
	g := m.games[id]
	m.mu.Unlock()
	if g == nil {
		return ErrCantObserve
	}
	if err := g.observe(ctx, name, l); err != nil {
		if errors.Is(err, ErrNotPlaying) {
			return ErrCantObserve // it ended meanwhile
		}
		return err
	}
	return nil
}

// Unobserve stops sending game id's events to l. Like the Java server it
// succeeds for any game in progress, observed or not.
func (m *Manager) Unobserve(ctx context.Context, l Listener, id int) error {
	m.mu.Lock()
	g := m.games[id]
	m.mu.Unlock()
	if g == nil {
		return ErrNotPlaying
	}
	return g.do(ctx, func() { g.unobserve(l) })
}

// UnobserveAll stops every observation by l, e.g. when it disconnects.
func (m *Manager) UnobserveAll(l Listener) {
	m.mu.Lock()
	gs := m.observing[l]
	delete(m.observing, l)
	m.mu.Unlock()
	// Without the lock: a game's goroutine may be waiting for it.
	for g := range gs {
		g.post(func() { g.unobserve(l) })
	}
}

// ObservedGames returns the IDs of the games l observes, in order.
func (m *Manager) ObservedGames(l Listener) []int {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]int, 0, len(m.observing[l]))
	for g := range m.observing[l] {
		ids = append(ids, g.ID())
	}
	slices.Sort(ids)
	return ids
}

// addObserver records that l observes g, unless the named player is
// barred because they're in a game. It runs on g's goroutine.
func (m *Manager) addObserver(listener Listener, game *Game, name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	// single-session: a player's only text connection can't observe while
	// they play. Checked under the lock so it can't race a game starting.
	if m.busyLocked(name) && !m.config.AllowMultipleSessions && !listener.JSON() {
		return false
	}
	if m.observing[listener] == nil {
		m.observing[listener] = make(map[*Game]struct{})
	}
	m.observing[listener][game] = struct{}{}
	return true
}

// removeObserver forgets that l observes g. It runs on g's goroutine.
func (m *Manager) removeObserver(l Listener, g *Game) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dropObservingLocked(l, g)
}

func (m *Manager) dropObservingLocked(l Listener, g *Game) {
	delete(m.observing[l], g)
	if len(m.observing[l]) == 0 {
		delete(m.observing, l)
	}
}

// change runs f under the lock, then sends event to every listener that
// can display the game, after releasing it. Protocol versions and game
// settings never change, so a listener skipped for a game's Add is skipped
// for its Remove too.
func (m *Manager) change(event protocol.Event, f func()) {
	var required int
	switch ev := event.(type) {
	case protocol.GameListAdded:
		required = ev.Game.RequiredLevel()
	case protocol.GameListRemoved:
		required = ev.Game.RequiredLevel()
	}
	m.announce.Lock()
	defer m.announce.Unlock()
	m.mu.Lock()
	f()
	// A session subscribing after this snapshot gets the list with this
	// change in it, so it must not get the event too.
	listeners := slices.Collect(maps.Keys(m.listeners))
	m.mu.Unlock()
	for _, l := range listeners {
		if l.Level() >= required {
			l.Send(event)
		}
	}
}

func (m *Manager) sendListLocked(listener Listener) {
	var list protocol.GameList
	for _, id := range slices.Sorted(maps.Keys(m.games)) {
		info := m.games[id].info
		if listener.Level() >= info.RequiredLevel() {
			list.Games = append(list.Games, info)
		}
	}
	listener.Send(list)
}
