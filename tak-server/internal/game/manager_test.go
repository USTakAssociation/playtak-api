package game

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/dbtest"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/games"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/players"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/online"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/seek"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/tak"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

// client is a fake session.
type client struct {
	version int
	mu      sync.Mutex
	events  []protocol.Event
	states  []protocol.GameState // kept apart, so tests of other events needn't list them
	games   [][]int              // each PlayerGames, kept apart likewise
}

func (c *client) Send(ev protocol.Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s, ok := ev.(protocol.GameState); ok {
		c.states = append(c.states, s)
		return
	}
	if g, ok := ev.(protocol.PlayerGames); ok {
		c.games = append(c.games, g.Games)
		return
	}
	// A list is recorded as one GameListAdded per game, as the text
	// protocol shows it, so an empty list records nothing.
	if list, ok := ev.(protocol.GameList); ok {
		for _, g := range list.Games {
			c.events = append(c.events, protocol.GameListAdded{Game: g})
		}
		return
	}
	c.events = append(c.events, ev)
}

// takeStates returns and clears the game states received so far.
func (c *client) takeStates() []protocol.GameState {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.states
	c.states = nil
	return s
}
func (c *client) Level() int                                  { return c.version }
func (c *client) Disconnect()                                 {}
func (c *client) Done() <-chan struct{}                       { return nil }
func (c *client) JSON() bool                                  { return false }
func (c *client) APIKeyLogin() bool                           { return false }
func (c *client) DisconnectFor(transport.CloseReason, string) {}

// take returns and clears the events received so far.
func (c *client) take() []protocol.Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	ev := c.events
	c.events = nil
	return ev
}

// waitFor waits until the client has received an event matching match.
func (c *client) waitFor(t *testing.T, match func(protocol.Event) bool) protocol.Event {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		for _, ev := range c.events {
			if match(ev) {
				c.mu.Unlock()
				return ev
			}
		}
		c.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for an event")
	return nil
}

type savedResults struct {
	mu      sync.Mutex
	results []games.Result
}

func (s *savedResults) Save(r games.Result) error {
	s.mu.Lock()
	s.results = append(s.results, r)
	s.mu.Unlock()
	return nil
}

func (s *savedResults) get() []games.Result {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.results)
}

type failingStore struct{}

func (failingStore) Insert(context.Context, games.Row) (int, error) {
	return 0, errors.New("database is locked")
}

type env struct {
	t       *testing.T
	m       *Manager
	seeks   *seek.Manager
	players *online.Registry
	results *savedResults
	now     time.Time
	timers  []*fakeTimer
	mu      sync.Mutex
	nextID  int
}

// fakeTimer fires when the env's clock is advanced past it.
type fakeTimer struct {
	e    *env
	at   time.Time
	f    func()
	done bool // fired or stopped
}

func (t *fakeTimer) Stop() bool {
	t.e.mu.Lock()
	defer t.e.mu.Unlock()
	was := !t.done
	t.done = true
	return was
}

func newEnv(t *testing.T, cfg Config) *env {
	t.Helper()
	if cfg.CommandTimeout == 0 {
		cfg.CommandTimeout = 5 * time.Second
	}
	if cfg.ReconnectTimeout == 0 {
		cfg.ReconnectTimeout = time.Minute
	}
	e := &env{t: t, seeks: seek.NewManager(), players: online.NewRegistry(), results: &savedResults{}, now: t0}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	e.m = NewManager(cfg, games.NewStore(dbtest.NewGamesDB(t)), players.NewStore(dbtest.NewPlayersDB(t)),
		e.results, e.seeks, e.players, log)
	e.m.now = func() time.Time { e.mu.Lock(); defer e.mu.Unlock(); return e.now }
	e.m.afterFunc = func(d time.Duration, f func()) timer {
		e.mu.Lock()
		defer e.mu.Unlock()
		t := &fakeTimer{e: e, at: e.now.Add(d), f: f}
		e.timers = append(e.timers, t)
		return t
	}
	return e
}

// advance moves the clock on and fires, in order, the timers that are due.
// Their callbacks run before advance returns, so work they post to a game
// is queued ahead of anything the test does next.
func (e *env) advance(d time.Duration) {
	e.mu.Lock()
	e.now = e.now.Add(d)
	var due []*fakeTimer
	for _, t := range e.timers {
		if !t.done && !t.at.After(e.now) {
			t.done = true
			due = append(due, t)
		}
	}
	e.mu.Unlock()
	slices.SortStableFunc(due, func(a, b *fakeTimer) int { return a.at.Compare(b.at) })
	for _, t := range due {
		t.f()
	}
}

// pending counts timers that are neither fired nor stopped.
func (e *env) pending() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, t := range e.timers {
		if !t.done {
			n++
		}
	}
	return n
}

// settle waits until g has handled everything queued so far.
func settle(g *Game) { g.do(context.Background(), func() {}) }

// login brings a guest online with one connection.
func (e *env) login(version int) (*online.Player, *client) {
	p := e.players.Guest("")
	c := &client{version: version}
	e.players.Attach(p, c)
	return p, c
}

// member brings a registered player online with one connection.
func (e *env) member(name string) (*online.Player, *client) {
	e.nextID++
	p := e.players.Acquire(players.Record{ID: e.nextID, Name: name})
	c := &client{}
	e.players.Attach(p, c)
	return p, c
}

// disconnect closes all of p's connections, each detaching from g as a
// session closing does.
func (e *env) disconnect(g *Game, p *online.Player) {
	for _, c := range p.Clients() {
		e.players.Detach(p, c)
		g.Detach(e.t.Context(), p.Name, c.(Listener))
	}
}

// seek posts a seek for p from its connection.
func (e *env) seek(p *online.Player, c *client, s protocol.GameSettings, opponent string) seek.Seek {
	e.t.Helper()
	sk, err := e.seeks.Post(c, seek.Request{Creator: p.Name, Opponent: opponent, Settings: s})
	if err != nil {
		e.t.Fatal(err)
	}
	return sk
}

var std5 = protocol.GameSettings{Size: 5, Time: 600, Increment: 30, Pieces: 21, Capstones: 1, Color: protocol.White}

// start has b accept a's white seek, so a plays white.
func (e *env) start() (g *Game, a *online.Player, ac *client, b *online.Player, bc *client) {
	e.t.Helper()
	a, ac = e.login(0)
	b, bc = e.login(0)
	sk := e.seek(a, ac, std5, "")
	g, err := e.m.Accept(e.t.Context(), b, bc, sk.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	ac.take()
	bc.take()
	return g, a, ac, b, bc
}

// stuckClient takes broadcasts slowly: once armed, its next Send waits for
// release.
type stuckClient struct {
	armed            atomic.Bool
	entered, release chan struct{}
}

func (c *stuckClient) Send(protocol.Event) {
	if c.armed.CompareAndSwap(true, false) {
		close(c.entered)
		<-c.release
	}
}
func (c *stuckClient) Level() int { return 0 }
func (c *stuckClient) JSON() bool { return false }

// A session slow to take a lobby broadcast doesn't hold up moves, which look
// up the game first, or lookups of the seek list. (Other broadcasts wait,
// to stay in order.)
func TestSlowBroadcastDoesNotBlockLookups(t *testing.T) {
	e := newEnv(t, Config{})
	g, a, _, _, _ := e.start()
	stuck := &stuckClient{entered: make(chan struct{}), release: make(chan struct{})}
	e.seeks.Subscribe(stuck)
	e.m.Subscribe(stuck)
	stuck.armed.Store(true)
	p, pc := e.login(0)
	go e.m.IfIdle(p.Name, func() { e.seeks.Post(pc, seek.Request{Creator: p.Name, Settings: std5}) })
	<-stuck.entered
	defer close(stuck.release)

	done := make(chan error, 1)
	go func() {
		if e.m.onlyGame(a.Name) != g {
			done <- errors.New("ForPlayer lost the game")
		} else if len(e.seeks.List()) != 1 {
			done <- errors.New("seek list doesn't have the new seek")
		}
		close(done)
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("blocked behind a broadcast")
	}
}

// An accept that arrives while the creator is posting waits for the post,
// so a client accepting a seek the moment its "Seek new" arrives isn't
// refused.
func TestAcceptWaitsForPost(t *testing.T) {
	e := newEnv(t, Config{})
	a, ac := e.login(0)
	b, bc := e.login(0)
	sk := e.seek(a, ac, std5, "")
	entered, release := make(chan struct{}), make(chan struct{})
	go e.m.IfIdle(a.Name, func() { close(entered); <-release })
	<-entered

	accepted := make(chan error, 1)
	go func() {
		_, err := e.m.Accept(t.Context(), b, bc, sk.ID)
		accepted <- err
	}()
	select {
	case err := <-accepted:
		t.Fatalf("accept didn't wait for the post: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-accepted:
		if err != nil {
			t.Fatalf("accept after the post: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("accept still waiting after the post")
	}
}

func TestAcceptStartsGame(t *testing.T) {
	e := newEnv(t, Config{})
	a, ac := e.login(0)
	b, bc := e.login(4)
	watcher := &client{}
	e.m.Subscribe(watcher)
	sk := e.seek(a, ac, std5, "")
	e.seek(b, bc, std5, "") // b's own seek goes away when the game starts

	g, err := e.m.Accept(t.Context(), b, bc, sk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if g.ID() != 1 {
		t.Errorf("game id %d, want the DB row id", g.ID())
	}
	info := protocol.GameInfo{ID: 1, White: a.Name, Black: b.Name, GameSettings: std5}
	if got := watcher.take(); !slices.Equal(got, []protocol.Event{protocol.GameListAdded{Game: info}}) {
		t.Errorf("watcher got %v", got)
	}
	// The seek's creator asked for white.
	if got := ac.take(); len(got) != 1 || got[0] != (protocol.GameStarted{Game: info, Color: protocol.White}) {
		t.Errorf("creator got %v", got)
	}
	if got := bc.take(); len(got) != 1 || got[0] != (protocol.GameStarted{Game: info, Color: protocol.Black}) {
		t.Errorf("acceptor got %v", got)
	}
	if n := len(e.seeks.List()); n != 0 {
		t.Errorf("%d seeks left, want both players' seeks removed", n)
	}
	if e.m.onlyGame(a.Name) != g || e.m.onlyGame(b.Name) != g {
		t.Error("both players should be in the game")
	}
	if e.m.IfIdle(a.Name, func() {}) {
		t.Error("a player in a game isn't idle")
	}
}

func TestAcceptRefusals(t *testing.T) {
	e := newEnv(t, Config{})
	a, ac := e.login(0)
	b, bc := e.login(0)
	c, cc := e.login(0)
	ctx := t.Context()

	own := e.seek(a, ac, std5, "")
	if _, err := e.m.Accept(ctx, a, ac, own.ID); !errors.Is(err, ErrCantAccept) {
		t.Errorf("own seek: %v", err)
	}
	private := e.seek(b, bc, std5, "Somebody")
	if _, err := e.m.Accept(ctx, c, cc, private.ID); !errors.Is(err, ErrNotForYou) {
		t.Errorf("seek addressed to someone else: %v", err)
	}
	if _, err := e.m.Accept(ctx, c, cc, 999); !errors.Is(err, ErrCantAccept) {
		t.Errorf("missing seek: %v", err)
	}
	dbs := std5
	dbs.Opening = protocol.OpeningDoubleBlackStack
	modern := &client{version: 4}
	e.players.Attach(a, modern)
	sk, _ := e.seeks.Post(modern, seek.Request{Creator: a.Name, Settings: dbs})
	if _, err := e.m.Accept(ctx, c, cc, sk.ID); !errors.Is(err, seek.ErrIncompatible) {
		t.Errorf("seek the acceptor's client can't display: %v", err)
	}
	// a has two connections, each with its own seek, plus b's.
	if n := len(e.seeks.List()); n != 3 {
		t.Errorf("refused accepts must not remove seeks: %d left", n)
	}
}

func TestCantAcceptOwnSeekFromAnotherConnection(t *testing.T) {
	e := newEnv(t, Config{AllowMultipleSessions: true})
	a, ac := e.login(0)
	second := &client{}
	e.players.Attach(a, second) // the same player in another tab
	own := e.seek(a, ac, std5, "")
	if _, err := e.m.Accept(t.Context(), a, second, own.ID); !errors.Is(err, ErrCantAccept) {
		t.Fatalf("accepting your own seek from another connection: %v", err)
	}
	if len(e.seeks.List()) != 1 || !e.m.IfIdle(a.Name, func() {}) {
		t.Error("a refused accept must leave the seek and the player as they were")
	}
}

func TestAcceptRefusedWhilePlaying(t *testing.T) {
	e := newEnv(t, Config{})
	_, a, _, _, _ := e.start()
	c, cc := e.login(0)
	sk := e.seek(c, cc, std5, "")
	extra := &client{}
	e.players.Attach(a, extra) // a second connection, not the one in the game
	if _, err := e.m.Accept(t.Context(), a, extra, sk.ID); !errors.Is(err, ErrGamesInProgress) {
		t.Errorf("acceptor already playing: %v", err)
	}
}

// With one game per opponent, playing the creator already gets its own
// reason.
func TestAcceptOneGamePerOpponent(t *testing.T) {
	e := newEnv(t, Config{})
	_, a, _, b, _ := e.start()
	ac, bc := &client{}, &client{}
	e.players.Attach(a, ac)
	e.players.Attach(b, bc)
	sk, _ := e.seeks.Create(ac, seek.Request{Creator: a.Name, Settings: std5, OneGamePerOpponent: true})
	if _, err := e.m.Accept(t.Context(), b, bc, sk.ID); !errors.Is(err, ErrAlreadyPlaying) {
		t.Errorf("accepting from the current opponent: %v", err)
	}
}

// Two connections of one player accepting two one-game-per-opponent seeks
// of the same creator at once start one game: a game still being created
// counts.
func TestConcurrentAcceptsKeepOneGamePerOpponent(t *testing.T) {
	e := newEnv(t, Config{})
	for range 50 {
		a, b := e.players.Guest(""), e.players.Guest("")
		ac, b1, b2 := &jsonClient{}, &jsonClient{}, &jsonClient{}
		e.players.Attach(a, ac)
		e.players.Attach(b, b1)
		e.players.Attach(b, b2)
		var seeks [2]seek.Seek
		for i := range seeks {
			sk, err := e.seeks.Create(ac, seek.Request{Creator: a.Name, Settings: std5, OneGamePerOpponent: true})
			if err != nil {
				t.Fatal(err)
			}
			seeks[i] = sk
		}
		var wg sync.WaitGroup
		var started atomic.Int32
		for i, c := range []*jsonClient{b1, b2} {
			wg.Go(func() {
				if _, err := e.m.Accept(t.Context(), b, c, seeks[i].ID); err == nil {
					started.Add(1)
				} else if !errors.Is(err, ErrAlreadyPlaying) {
					t.Errorf("accept: %v", err)
				}
			})
		}
		wg.Wait()
		if n := started.Load(); n != 1 {
			t.Fatalf("%d games started between the same two players", n)
		}
	}
}

func TestConcurrentAcceptsStartOneGame(t *testing.T) {
	e := newEnv(t, Config{})
	a, ac := e.login(0)
	sk := e.seek(a, ac, std5, "")
	var wg sync.WaitGroup
	var mu sync.Mutex
	started := 0
	for range 8 {
		p, c := e.login(0)
		wg.Go(func() {
			if _, err := e.m.Accept(t.Context(), p, c, sk.ID); err == nil {
				mu.Lock()
				started++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if started != 1 {
		t.Errorf("%d games started from one seek", started)
	}
}

func TestInsertFailureReleasesPlayers(t *testing.T) {
	e := newEnv(t, Config{})
	e.m.store = failingStore{}
	a, ac := e.login(0)
	b, bc := e.login(0)
	sk := e.seek(a, ac, std5, "")
	if _, err := e.m.Accept(t.Context(), b, bc, sk.ID); err == nil {
		t.Fatal("expected an error")
	}
	if !e.m.IfIdle(a.Name, func() {}) || !e.m.IfIdle(b.Name, func() {}) {
		t.Error("players must be free to play again")
	}
	// Both are told: the seek's owner and the acceptor.
	want := []protocol.Event{protocol.Notice{Text: "Could not start the game. Please try again."}}
	if got := ac.take(); !slices.Equal(got, want) {
		t.Errorf("seek owner got %v", got)
	}
	if got := bc.take(); !slices.Equal(got, want) {
		t.Errorf("acceptor got %v", got)
	}
}

func TestMoves(t *testing.T) {
	e := newEnv(t, Config{})
	g, a, ac, b, bc := e.start()
	ctx := t.Context()

	if err := g.Place(ctx, b.Name, "A1", tak.Flat); err == nil || err.Error() != "Not your turn" {
		t.Errorf("black first: %v", err)
	}
	if err := g.Place(ctx, "stranger", "A1", tak.Flat); !errors.Is(err, ErrNotPlaying) {
		t.Errorf("stranger: %v", err)
	}
	e.advance(5 * time.Second)
	if err := g.Place(ctx, a.Name, "A1", tak.Flat); err != nil {
		t.Fatal(err)
	}
	wantTime := protocol.GameTime{GameID: 1, White: 630_000, Black: 600_000}
	if got := ac.take(); !slices.Equal(got, []protocol.Event{wantTime}) {
		t.Errorf("mover got %v", got)
	}
	if got := bc.take(); !slices.Equal(got, []protocol.Event{wantTime, protocol.MovePlayed{GameID: 1, Move: "P A1"}}) {
		t.Errorf("opponent got %v", got)
	}

	e.advance(7 * time.Second)
	if err := g.Place(ctx, b.Name, "E5", tak.Flat); err != nil {
		t.Fatal(err)
	}
	if got := ac.take(); len(got) != 2 || got[0] != (protocol.GameTime{GameID: 1, White: 630_000, Black: 623_000}) {
		t.Errorf("after black's move: %v", got)
	}
	bc.take()
	// A1 holds black's stone (white placed it in the opening swap).
	if err := g.Move(ctx, a.Name, "A1", "A2", []int{1}, false); err == nil || err.Error() != "You don't control that stack" {
		t.Errorf("illegal move: %v", err)
	}
	if tps, _ := g.TPS(ctx, a.Name); tps != "x4,1/x5/x5/x5/2,x4 1 2" {
		t.Errorf("TPS %q", tps)
	}
	if sq, _ := g.SquareString(ctx, b.Name, "A1"); sq != "[f]" {
		t.Errorf("A1 %q", sq)
	}
	if _, err := g.TPS(ctx, "stranger"); !errors.Is(err, ErrNotPlaying) {
		t.Errorf("stranger TPS: %v", err)
	}
}

func TestRoadWinEndsGame(t *testing.T) {
	e := newEnv(t, Config{})
	watcher := &client{}
	e.m.Subscribe(watcher)
	g, a, ac, b, bc := e.start()
	watcher.take()
	ctx := t.Context()
	moves := []struct {
		name, sq string
	}{{a.Name, "E5"}, {b.Name, "A1"}, {a.Name, "B1"}, {b.Name, "A5"}, {a.Name, "C1"}, {b.Name, "B5"}, {a.Name, "D1"}, {b.Name, "C5"}}
	for _, m := range moves {
		if err := g.Place(ctx, m.name, m.sq, tak.Flat); err != nil {
			t.Fatal(m, err)
		}
	}
	ac.take()
	bc.take()
	if err := g.Place(ctx, a.Name, "E1", tak.Flat); err != nil {
		t.Fatal(err)
	}
	over := protocol.GameOver{GameID: 1, Result: "R-0", Reason: protocol.ReasonRoad, Winner: a.Name}
	if got := ac.take(); len(got) != 2 || got[1] != over {
		t.Errorf("winner got %v", got)
	}
	if got := bc.take(); len(got) != 3 || got[2] != over {
		t.Errorf("loser got %v", got)
	}
	if got := watcher.take(); len(got) != 1 || got[0] != (protocol.GameListRemoved{Game: g.Info()}) {
		t.Errorf("watcher got %v", got)
	}
	want := games.Result{ID: 1, Notation: "P E5,P A1,P B1,P A5,P C1,P B5,P D1,P C5,P E1", Result: "R-0"}
	if got := e.results.get(); len(got) != 1 || got[0] != want {
		t.Errorf("saved %+v", got)
	}
	if e.m.onlyGame(a.Name) != nil {
		t.Error("players should be free after the game")
	}
	if err := g.Place(ctx, b.Name, "D5", tak.Flat); !errors.Is(err, ErrNotPlaying) {
		t.Errorf("move after game over: %v", err)
	}
}

func TestResign(t *testing.T) {
	e := newEnv(t, Config{})
	g, a, ac, b, bc := e.start()
	if err := g.Resign(t.Context(), a.Name); err != nil {
		t.Fatal(err)
	}
	over := protocol.GameOver{GameID: 1, Result: "0-1", Reason: protocol.ReasonResign, Winner: b.Name}
	if got := ac.take(); !slices.Equal(got, []protocol.Event{over}) {
		t.Errorf("white got %v", got)
	}
	if got := bc.take(); !slices.Equal(got, []protocol.Event{over}) {
		t.Errorf("black got %v", got)
	}
	if got := e.results.get(); len(got) != 1 || got[0].Result != "0-1" || got[0].Notation != "" {
		t.Errorf("saved %+v", got)
	}
	if err := g.Resign(t.Context(), b.Name); !errors.Is(err, ErrNotPlaying) {
		t.Errorf("resigning a finished game: %v", err)
	}
}

func TestDisconnectAndAbandon(t *testing.T) {
	e := newEnv(t, Config{ReconnectTimeout: 1500 * time.Millisecond})
	g, a, ac, b, bc := e.start()
	e.disconnect(g, b)
	msg := ac.take()
	if want := (protocol.PlayerAway{GameID: 1, Name: b.Name, ReconnectMS: 1000}); len(msg) != 1 || msg[0] != want {
		t.Errorf("got %v, want %v (the window rounds down to whole seconds)", msg, want)
	}
	e.advance(1499 * time.Millisecond)
	settle(g)
	if len(e.results.get()) != 0 {
		t.Fatal("abandoned before the window closed")
	}
	e.advance(time.Millisecond)
	settle(g)
	if got := ac.take(); len(got) != 1 || got[0] != (protocol.GameOver{GameID: 1, Result: "1-0", Reason: protocol.ReasonAbandon, Winner: a.Name, Quitter: b.Name}) {
		t.Errorf("stayer got %v", got)
	}
	if got := e.results.get(); len(got) != 1 || got[0].Result != "1-0" {
		t.Errorf("saved %+v", got)
	}
	for _, ev := range bc.take() {
		if _, ok := ev.(protocol.GameOver); ok {
			t.Error("the player who left isn't told")
		}
	}
}

func TestTournamentReconnectWindow(t *testing.T) {
	e := newEnv(t, Config{ReconnectTimeout: time.Minute, TournamentReconnectTimeout: 15 * time.Minute})
	a, ac := e.member("alice")
	b, bc := e.member("bob")
	s := std5
	s.Tournament = true
	sk := e.seek(a, ac, s, "")
	g, err := e.m.Accept(t.Context(), b, bc, sk.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.disconnect(g, b)
	ac.waitFor(t, func(ev protocol.Event) bool {
		return ev == protocol.PlayerAway{GameID: 1, Name: b.Name, ReconnectMS: 900_000}
	})
}

func TestDisconnectMessageUsesClockOnTheirTurn(t *testing.T) {
	e := newEnv(t, Config{ReconnectTimeout: 2 * time.Minute})
	g, a, ac, b, bc := e.start()
	ctx := t.Context()
	g.Place(ctx, a.Name, "A1", tak.Flat) // free first ply: white 630s
	g.Place(ctx, b.Name, "E5", tak.Flat) // instant: black 630s
	// White, to move, thinks until 40.5s remain.
	e.advance(630*time.Second - 40500*time.Millisecond)
	ac.take()
	bc.take()

	// Black isn't to move, so only the window counts.
	e.disconnect(g, b)
	ac.waitFor(t, func(ev protocol.Event) bool {
		return ev == protocol.PlayerAway{GameID: 1, Name: b.Name, ReconnectMS: 120_000}
	})
	// Black returns (a disconnected player is sent nothing), then white
	// leaves: white's clock runs out before the window, rounded up.
	e.players.Attach(b, bc)
	if err := g.Reconnected(ctx, b, bc); err != nil {
		t.Fatal(err)
	}
	e.disconnect(g, a)
	bc.waitFor(t, func(ev protocol.Event) bool {
		return ev == protocol.PlayerAway{GameID: 1, Name: a.Name, ReconnectMS: 40_500} // "41 seconds" in text
	})
}

func TestDisconnectedPlayerIsSentNothing(t *testing.T) {
	e := newEnv(t, Config{})
	g, a, ac, b, bc := e.start()
	ctx := t.Context()
	e.disconnect(g, b)
	if err := g.Place(ctx, a.Name, "A1", tak.Flat); err != nil {
		t.Fatal(err)
	}
	if got := bc.take(); len(got) != 0 {
		t.Errorf("disconnected player was sent %v", got)
	}
	if got := ac.take(); len(got) < 2 {
		t.Errorf("the connected player still gets events: %v", got)
	}
}

// A player who leaves while their game is being set up, when the game can't
// be found yet to report it, still gets a reconnect window and loses if they
// don't return.
func TestDisconnectDuringStartIsReported(t *testing.T) {
	e := newEnv(t, Config{ReconnectTimeout: time.Minute})
	a, ac := e.login(0)
	b, bc := e.login(0)
	sk := e.seek(a, ac, std5, "")
	e.players.Detach(b, bc) // b's session closed; Closed found no game yet
	g, err := e.m.Accept(t.Context(), b, bc, sk.ID)
	if err != nil {
		t.Fatal(err)
	}
	settle(g)
	if !slices.ContainsFunc(ac.take(), func(ev protocol.Event) bool {
		m, ok := ev.(protocol.PlayerAway)
		return ok && m.Name == b.Name
	}) {
		t.Fatal("opponent wasn't told about the disconnect")
	}
	e.advance(2 * time.Minute)
	settle(g)
	if got := e.results.get(); len(got) != 1 {
		t.Fatalf("results %v, want the game abandoned", got)
	}
}

// blockingStore holds Insert until released, keeping Accept in setup.
type blockingStore struct {
	Store
	entered, release chan struct{}
}

func (s blockingStore) Insert(ctx context.Context, r games.Row) (int, error) {
	close(s.entered)
	<-s.release
	return s.Store.Insert(ctx, r)
}

// A registered player who drops and logs in again while their game is being
// set up gets the game on their new connection, and doesn't forfeit.
func TestReconnectDuringStartGetsTheGame(t *testing.T) {
	e := newEnv(t, Config{ReconnectTimeout: time.Minute})
	record := players.Record{ID: 7, Name: "Alice"}
	a := e.players.Acquire(record)
	ac := &client{}
	e.players.Attach(a, ac)
	b, bc := e.login(0)
	sk := e.seek(a, ac, std5, "")
	store := blockingStore{Store: e.m.store, entered: make(chan struct{}), release: make(chan struct{})}
	e.m.store = store

	started := make(chan *Game, 1)
	go func() {
		g, err := e.m.Accept(t.Context(), b, bc, sk.ID)
		if err != nil {
			t.Error(err)
		}
		started <- g
	}()
	<-store.entered
	e.players.Detach(a, ac) // Alice drops, and logs in again on a new connection
	again := e.players.Acquire(record)
	againConn := &client{}
	e.players.Attach(again, againConn)
	close(store.release)
	g := <-started
	if g == nil {
		t.FailNow()
	}
	settle(g)

	if !slices.ContainsFunc(againConn.take(), func(ev protocol.Event) bool {
		_, ok := ev.(protocol.GameStarted)
		return ok
	}) {
		t.Error("the new connection didn't get Game Start")
	}
	if slices.ContainsFunc(bc.take(), func(ev protocol.Event) bool { _, ok := ev.(protocol.PlayerAway); return ok }) {
		t.Error("opponent told about a disconnect, but Alice is online")
	}
	e.advance(2 * time.Minute)
	settle(g)
	if got := e.results.get(); len(got) != 0 {
		t.Fatalf("results %v, want the game still on", got)
	}
}

// Commands queued while a game is being set up can fill its inbox before it
// runs; reporting a player who left meanwhile must not wait for room.
func TestDisconnectDuringStartWithFullInbox(t *testing.T) {
	e := newEnv(t, Config{ReconnectTimeout: time.Minute})
	a, ac := e.login(0)
	b, bc := e.login(0)
	sk := e.seek(a, ac, std5, "")
	e.players.Detach(b, bc)
	stuck := &stuckClient{entered: make(chan struct{}), release: make(chan struct{})}
	e.m.Subscribe(stuck)
	stuck.armed.Store(true)

	started := make(chan *Game, 1)
	go func() {
		g, _ := e.m.Accept(t.Context(), b, bc, sk.ID)
		started <- g
	}()
	<-stuck.entered // the game is findable; its GameListAdded is going out
	g := e.m.onlyGame(a.Name)
	for i := range cap(g.inbox) {
		go e.m.Observe(t.Context(), fmt.Sprint("watcher", i), &client{}, g.ID())
	}
	for len(g.inbox) < cap(g.inbox) {
		time.Sleep(time.Millisecond)
	}
	close(stuck.release)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("Accept stuck reporting the disconnect")
	}
}

func TestStaleDisconnectIsIgnored(t *testing.T) {
	e := newEnv(t, Config{ReconnectTimeout: time.Minute})
	g, _, ac, b, bc := e.start()
	// An old session's cleanup detaches it after the player has already
	// logged in again: still following the game, so nothing happens.
	fresh := &client{}
	e.players.Attach(b, fresh)
	if err := g.Reconnected(t.Context(), b, fresh); err != nil {
		t.Fatal(err)
	}
	ac.take()
	fresh.take()
	e.players.Detach(b, bc)
	g.Detach(t.Context(), b.Name, bc)
	if got := ac.take(); len(got) != 0 {
		t.Errorf("opponent got %v for a player who is online", got)
	}
	e.advance(2 * time.Minute)
	settle(g)
	if len(e.results.get()) != 0 {
		t.Fatal("a stale disconnect must not abandon the game")
	}
	if got := fresh.take(); len(got) != 0 {
		t.Errorf("the player still connected got %v", got)
	}
}

func TestReconnectCancelsAbandon(t *testing.T) {
	e := newEnv(t, Config{ReconnectTimeout: time.Minute})
	g, a, ac, b, _ := e.start()
	ctx := t.Context()
	g.Place(ctx, a.Name, "A1", tak.Flat)
	ac.take()

	e.disconnect(g, b)
	fresh := &client{}
	if err := g.Reconnected(ctx, b, fresh); err != nil {
		t.Fatal(err)
	}
	info := g.Info()
	want := []protocol.Event{
		protocol.GameStarted{Game: info, Color: protocol.Black},
		protocol.MovePlayed{GameID: 1, Move: "P A1"},
		protocol.GameTime{GameID: 1, White: 630_000, Black: 600_000},
		protocol.ServerMessage{Text: "Your game is resumed"},
	}
	if got := fresh.take(); !slices.Equal(got, want) {
		t.Errorf("rejoin sent\n got %v\nwant %v", got, want)
	}
	ac.waitFor(t, func(ev protocol.Event) bool { return ev == protocol.PlayerBack{GameID: 1, Name: b.Name} })
	e.advance(2 * time.Minute)
	settle(g)
	if len(e.results.get()) != 0 || e.m.onlyGame(a.Name) != g {
		t.Error("the game must continue after reconnecting")
	}
}

func TestCommandTimeout(t *testing.T) {
	e := newEnv(t, Config{CommandTimeout: 100 * time.Millisecond})
	g, a, _, _, _ := e.start()
	block := make(chan struct{})
	g.post(func() { <-block }) // wedge the game's goroutine
	defer close(block)
	if err := g.Place(t.Context(), a.Name, "A1", tak.Flat); !errors.Is(err, ErrTimeout) {
		t.Errorf("err %v, want ErrTimeout", err)
	}
}

func TestTimedOutCommandNeverRuns(t *testing.T) {
	e := newEnv(t, Config{CommandTimeout: 100 * time.Millisecond})
	g, a, ac, _, bc := e.start()
	block := make(chan struct{})
	g.post(func() { <-block }) // wedge the game's goroutine
	if err := g.Place(t.Context(), a.Name, "A1", tak.Flat); !errors.Is(err, ErrTimeout) {
		t.Fatalf("err %v, want ErrTimeout", err)
	}
	close(block) // the game catches up
	settle(g)
	// ErrTimeout means the move wasn't considered: it must not be played late.
	if moves := g.engine.Moves(); len(moves) != 0 {
		t.Errorf("timed-out move was played: %v", moves)
	}
	if got := append(ac.take(), bc.take()...); len(got) != 0 {
		t.Errorf("events sent for a timed-out move: %v", got)
	}
}

func TestCommandTimingOutWhileRunning(t *testing.T) {
	e := newEnv(t, Config{CommandTimeout: 100 * time.Millisecond})
	g, _, _, _, _ := e.start()
	block := make(chan struct{})
	defer close(block)
	// Started, but not finished in time: the outcome can't be known.
	if err := g.do(t.Context(), func() { <-block }); !errors.Is(err, ErrOutcomeUnknown) {
		t.Errorf("err %v, want ErrOutcomeUnknown", err)
	}
}

func TestGameListGating(t *testing.T) {
	e := newEnv(t, Config{})
	a, ac := e.login(4)
	b, bc := e.login(4)
	old, modern := &client{version: 3}, &client{version: 4}
	e.m.Subscribe(old)
	e.m.Subscribe(modern)
	dbs := std5
	dbs.Opening = protocol.OpeningDoubleBlackStack
	sk := e.seek(a, ac, dbs, "")
	if _, err := e.m.Accept(t.Context(), b, bc, sk.ID); err != nil {
		t.Fatal(err)
	}
	if got := old.take(); len(got) != 0 {
		t.Errorf("old client was sent %v", got)
	}
	if got := modern.take(); len(got) != 1 {
		t.Errorf("modern client got %v", got)
	}
	late := &client{version: 4}
	e.m.Subscribe(late)
	if got := late.take(); len(got) != 1 {
		t.Errorf("Subscribe should send the current game list: %v", got)
	}
	e.m.SendList(old)
	if got := old.take(); len(got) != 0 {
		t.Errorf("GameList showed an incompatible game: %v", got)
	}
}

func TestBotFlag(t *testing.T) {
	e := newEnv(t, Config{})
	a, ac := e.login(0)
	bot := e.players.Acquire(players.Record{ID: 50, Name: "TakBot", IsBot: true})
	bc := &client{}
	e.players.Attach(bot, bc)
	sk := e.seek(a, ac, std5, "")
	g, err := e.m.Accept(t.Context(), bot, bc, sk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !g.Info().Bot() {
		t.Error("a game with a bot in either seat is a bot game")
	}
}

func TestForfeit(t *testing.T) {
	e := newEnv(t, Config{})
	_, a, ac, b, bc := e.start()
	ctx := t.Context()
	if had, err := e.m.Forfeit(ctx, "nobody"); had || err != nil {
		t.Errorf("no game: %v %v", had, err)
	}
	if had, err := e.m.Forfeit(ctx, b.Name); !had || err != nil {
		t.Fatalf("%v %v", had, err)
	}
	for _, c := range []*client{ac, bc} {
		if got := c.take(); !slices.Equal(got, []protocol.Event{protocol.GameOver{GameID: 1, Result: "1-0", Reason: protocol.ReasonBan, Winner: a.Name}}) {
			t.Errorf("got %v", got)
		}
	}
	if e.m.onlyGame(a.Name) != nil {
		t.Error("game should be over")
	}
}

// onlyGame returns the named player's one game in progress, or nil.
func (m *Manager) onlyGame(name string) *Game {
	if games := m.ForPlayer(name); len(games) == 1 {
		return games[0]
	}
	return nil
}
