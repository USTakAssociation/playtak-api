package session

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/auth"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/chat"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/dbtest"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/games"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/players"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/game"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/moderation"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/online"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/seek"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

// fakeConn stands in for a transport connection. Closing it ends the
// "connection" the way a real transport would: the peer's Closed runs next.
type fakeConn struct {
	lines   chan string
	peer    transport.Peer
	session *Session // behind peer, which is its protocol router

	once    sync.Once
	reason  transport.CloseReason
	closed  chan struct{}
	framing transport.Framing
}

func (c *fakeConn) Send(line string) {
	select {
	case <-c.closed:
	default:
		c.lines <- line
	}
}

func (c *fakeConn) Close(reason transport.CloseReason) {
	c.once.Do(func() {
		c.reason = reason
		close(c.closed)
		go c.peer.Closed()
	})
}

func (c *fakeConn) RemoteAddr() string         { return "test" }
func (c *fakeConn) Framing() transport.Framing { return c.framing }

type harness struct {
	t       *testing.T
	m       *Manager
	store   *players.Store
	gamesDB *sql.DB
	mail    *sentMail
}

// sentMail records emails instead of sending them.
type sentMail struct {
	mu   sync.Mutex
	sent []string // "to|subject|body"
}

func (m *sentMail) Send(_ context.Context, to, subject, body string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, to+"|"+subject+"|"+body)
	return nil
}

func (m *sentMail) all() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.sent...)
}

func newHarness(t *testing.T, cfg Config) *harness {
	return newHarnessWithGames(t, cfg, game.Config{ReconnectTimeout: time.Minute, CommandTimeout: 5 * time.Second, AllowMultipleSessions: cfg.AllowMultipleSessions})
}

func newHarnessWithGames(t *testing.T, cfg Config, gameCfg game.Config) *harness {
	t.Helper()
	conn := dbtest.NewPlayersDB(t)
	store := players.NewStore(conn)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	mail := &sentMail{}
	authSvc := auth.NewService(store, players.NewTokenStore(conn), mail, log)
	registry := online.NewRegistry()
	seeks := seek.NewManager()

	gamesDB := dbtest.NewGamesDB(t)
	gameStore := games.NewStore(gamesDB)
	results := games.NewResults(gameStore, filepath.Join(t.TempDir(), "pending.jsonl"), log)
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() { results.Run(ctx); close(stopped) }()
	// Wait for the writer to stop before its temp dir is removed.
	t.Cleanup(func() { cancel(); <-stopped })
	gm := game.NewManager(gameCfg, gameStore, store, results, seeks, registry, log)

	m := NewManager(t.Context(), Services{
		Auth:       authSvc,
		Players:    registry,
		Seeks:      seeks,
		Games:      gm,
		Chat:       chat.NewService(log),
		Moderation: moderation.NewService(store, authSvc, gm, registry, mail, log),
		History:    gameStore,
	}, cfg, log)
	// Every change broadcast at once, as before coalescing, so tests see a
	// fixed order. presence_test.go covers coalescing.
	m.presenceEvery = 0
	return &harness{t: t, m: m, store: store, gamesDB: gamesDB, mail: mail}
}

// addPlayer creates a registered player whose password is "password".
func (h *harness) addPlayer(name string, mod bool) {
	h.t.Helper()
	// bcrypt hash of "password"
	const hash = "$2a$10$JpGWa00gDsDtJK0Ttq/dD.F2zTj9kCkdcHwO5pIZFfWbT3CfDY/C6"
	if _, err := h.store.Create(h.t.Context(), name, name+"@example.com", hash); err != nil {
		h.t.Fatal(err)
	}
	if mod {
		h.store.SetFlag(h.t.Context(), name, players.FlagMod, true)
	}
}

type client struct {
	t    *testing.T
	conn *fakeConn
}

// connect opens a connection and consumes the greeting.
func (h *harness) connect() *client {
	h.t.Helper()
	fc := &fakeConn{lines: make(chan string, 100), closed: make(chan struct{})}
	fc.peer = h.m.Accept(fc)
	for _, s := range h.m.snapshot() {
		if s.conn == fc.peer.(connection) {
			fc.session = s
		}
	}
	c := &client{t: h.t, conn: fc}
	c.expect("Welcome!")
	c.expect("Login or Register")
	return c
}

func (c *client) send(line string) { c.conn.peer.HandleLine(line) }

func (c *client) recv() string {
	c.t.Helper()
	select {
	case l := <-c.conn.lines:
		return l
	case <-time.After(5 * time.Second):
		c.t.Fatal("timed out waiting for a message")
		return ""
	}
}

func (c *client) expect(want string) {
	c.t.Helper()
	if got := c.recv(); got != want {
		c.t.Errorf("got %q, want %q", got, want)
	}
}

func (c *client) drainUntil(prefix string) string {
	c.t.Helper()
	for {
		if l := c.recv(); strings.HasPrefix(l, prefix) {
			return l
		}
	}
}

// settle discards messages until none arrives for a moment, e.g. presence
// updates from other logins.
func (c *client) settle() {
	for {
		select {
		case <-c.conn.lines:
		case <-time.After(50 * time.Millisecond):
			return
		}
	}
}

func (c *client) expectNothing() {
	c.t.Helper()
	select {
	case l := <-c.conn.lines:
		c.t.Errorf("unexpected message %q", l)
	case <-time.After(50 * time.Millisecond):
	}
}

func (c *client) expectClosed(reason transport.CloseReason) {
	c.t.Helper()
	select {
	case <-c.conn.closed:
		if c.conn.reason != reason {
			c.t.Errorf("closed with %v, want %v", c.conn.reason, reason)
		}
	case <-time.After(5 * time.Second):
		c.t.Fatal("connection not closed")
	}
}

func TestGuestLogin(t *testing.T) {
	h := newHarness(t, Config{})
	c := h.connect()
	c.send("Login Guest")
	c.expect("Welcome Guest1!")
	c.expect("Online 1")
	c.expect(`OnlinePlayers ["Guest1"]`)
}

func TestNamedLogin(t *testing.T) {
	h := newHarness(t, Config{})
	h.addPlayer("alice", false)
	h.addPlayer("modbob", true)

	a := h.connect()
	a.send("Login alice wrongpass")
	a.expect("Authentication failure")
	a.send("Login alice password")
	a.expect("Welcome alice!")
	a.expect("Online 1")
	a.expect(`OnlinePlayers ["alice"]`)

	b := h.connect()
	b.send("Login modbob password")
	b.expect("Welcome modbob!")
	b.expect("Is Mod")
	b.expect("Online 2")
	b.expect(`OnlinePlayers ["alice", "modbob"]`)
	a.expect("Online 2")
	a.expect(`OnlinePlayers ["alice", "modbob"]`)
}

func TestUnknownCommands(t *testing.T) {
	h := newHarness(t, Config{})
	c := h.connect()
	c.send("nonsense command xyz")
	c.expect("NOK")
	c.send("ChangePassword old123 new123") // only after login
	c.expect("NOK")
	c.send("Login Guest")
	c.drainUntil("OnlinePlayers")
	c.send("Login Guest") // not after login
	c.expect("NOK")
}

func TestPingAndProtocol(t *testing.T) {
	h := newHarness(t, Config{})
	c := h.connect()
	c.send("PING")
	c.expect("OK")
	c.send("Protocol 4")
	c.expect("OK")
	c.send("Client TakWeb-16.05.26")
	c.expect("Shout <Server> Your Playtak client is unfortunately no longer compatible. Please go to https://www.playtak.com in order to play.")
	c.send("Client TestSuite-1.0")
	c.expect("OK")
}

func TestSecondLoginKicksFirstByDefault(t *testing.T) {
	h := newHarness(t, Config{})
	h.addPlayer("alice", false)
	c1 := h.connect()
	c1.send("Login alice password")
	c1.drainUntil("OnlinePlayers")

	c2 := h.connect()
	c2.send("Login alice password")
	c1.expect("Message You've logged in from another window. Disconnecting")
	c1.expectClosed(transport.CloseKicked)
	c2.expect("Welcome alice!")
	c2.expect("Online 1")
}

func TestGuestTokenRejoinKicksFirst(t *testing.T) {
	h := newHarness(t, Config{})
	c1 := h.connect()
	c1.send("Login Guest abcdefghijklmnopqrst")
	c1.expect("Welcome Guest1!")
	c1.drainUntil("OnlinePlayers")

	c2 := h.connect()
	c2.send("Login Guest abcdefghijklmnopqrst")
	c1.expect("Message You've logged in from another window. Disconnecting")
	c1.expectClosed(transport.CloseKicked)
	c2.expect("Welcome Guest1!")
}

// stuckClient is an old connection that never finishes closing when kicked.
type stuckClient struct {
	once   sync.Once
	kicked chan struct{}
}

func (c *stuckClient) Send(protocol.Event)                         {}
func (c *stuckClient) Level() int                                  { return 0 }
func (c *stuckClient) Disconnect()                                 { c.once.Do(func() { close(c.kicked) }) }
func (c *stuckClient) Done() <-chan struct{}                       { return nil }
func (c *stuckClient) JSON() bool                                  { return false }
func (c *stuckClient) APIKeyLogin() bool                           { return false }
func (c *stuckClient) DisconnectFor(transport.CloseReason, string) { c.Disconnect() }

// A login waiting for another player's old connection to close doesn't hold
// up everyone else's (#70).
func TestLoginNotHeldUpByAnotherPlayersKick(t *testing.T) {
	h := newHarness(t, Config{})
	slow := h.m.players.Guest("slowslowslowslowslow")
	stuck := &stuckClient{kicked: make(chan struct{})}
	h.m.players.Attach(slow, stuck)
	go h.m.bind(&Session{}, slow.Name, true, func() *online.Player { return slow })
	<-stuck.kicked // that login now waits up to kickWait for stuck

	start := time.Now()
	c := h.connect()
	c.send("Login Guest")
	c.drainUntil("Welcome ")
	if waited := time.Since(start); waited > kickWait/2 {
		t.Errorf("login took %v behind another player's kick", waited)
	}
}

// Two first logins for one account at the same moment end as if they came
// one after the other: the second gets the player the first attached, and
// replaces it, rather than a second player of the same name.
func TestSimultaneousFirstLoginsLeaveOneSession(t *testing.T) {
	h := newHarness(t, Config{})
	h.addPlayer("alice", false)
	record := players.Record{Name: "alice"}
	c1, c2 := h.connect(), h.connect()
	s1, s2 := c1.conn.session, c2.conn.session

	inFirst, release := make(chan struct{}), make(chan struct{})
	first, second := make(chan *online.Player), make(chan *online.Player)
	go func() {
		p, _ := h.m.bind(s1, record.Name, true, func() *online.Player {
			// Neither login has attached yet: without the lock around
			// acquire, the second would make a player of its own.
			p := h.m.players.Acquire(record)
			close(inFirst)
			<-release
			return p
		})
		first <- p
	}()
	<-inFirst
	go func() {
		p, _ := h.m.bind(s2, record.Name, true, func() *online.Player { return h.m.players.Acquire(record) })
		second <- p
	}()
	time.Sleep(20 * time.Millisecond) // the second login is under way
	close(release)

	p1, p2 := <-first, <-second
	if p1 != p2 {
		t.Fatal("two players for one account")
	}
	c1.expect("Message You've logged in from another window. Disconnecting")
	if n := len(p2.Clients()); n != 1 {
		t.Errorf("%d sessions for alice, want 1", n)
	}
}

// A login that waits for another to finish reads the account again, so a
// gag made meanwhile isn't undone by the record it started with.
func TestWaitingLoginKeepsGagMadeMeanwhile(t *testing.T) {
	h := newHarness(t, Config{})
	h.addPlayer("alice", false)
	record, err := h.store.ByName(t.Context(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	alice := h.m.players.Acquire(record)
	stuck := &stuckClient{kicked: make(chan struct{})}
	h.m.players.Attach(alice, stuck)
	first := h.connect().conn.session
	go h.m.bind(first, "alice", true, func() *online.Player { return h.m.players.Acquire(record) })
	<-stuck.kicked // the first login holds alice's lock for up to kickWait

	c := h.connect()
	go c.send("Login alice password")
	time.Sleep(50 * time.Millisecond) // the second login has read alice's record and waits for the lock
	if err := h.store.SetFlag(t.Context(), "alice", players.FlagGagged, true); err != nil {
		t.Fatal(err)
	}
	gagged, _ := h.store.ByName(t.Context(), "alice")
	h.m.players.Refresh(gagged) // as a moderator's gag does
	c.drainUntil("Welcome ")

	if p := h.m.players.Lookup("alice"); p == nil || !p.IsGagged() {
		t.Fatal("the waiting login undid the gag")
	}
}

// The same for a ban: the waiting login is refused.
func TestWaitingLoginRefusedAfterBan(t *testing.T) {
	h := newHarness(t, Config{})
	h.addPlayer("alice", false)
	record, _ := h.store.ByName(t.Context(), "alice")
	alice := h.m.players.Acquire(record)
	stuck := &stuckClient{kicked: make(chan struct{})}
	h.m.players.Attach(alice, stuck)
	first := h.connect().conn.session
	go h.m.bind(first, "alice", true, func() *online.Player { return h.m.players.Acquire(record) })
	<-stuck.kicked

	c := h.connect()
	go c.send("Login alice password")
	time.Sleep(50 * time.Millisecond)
	if err := h.store.SetFlag(t.Context(), "alice", players.FlagBanned, true); err != nil {
		t.Fatal(err)
	}
	c.drainUntil("Authentication failure")
}

func TestMultipleSessionsWhenAllowed(t *testing.T) {
	h := newHarness(t, Config{AllowMultipleSessions: true})
	h.addPlayer("alice", false)
	c1 := h.connect()
	c1.send("Login alice password")
	c1.drainUntil("OnlinePlayers")

	c2 := h.connect()
	c2.send("Login alice password")
	c2.expect("Welcome alice!")
	c2.expect("Online 1") // distinct players, not connections
	c2.expect(`OnlinePlayers ["alice"]`)
	c1.expect("Online 1")
	c1.expect(`OnlinePlayers ["alice"]`)

	// Closing one session leaves alice online through the other.
	c1.send("quit")
	c1.expectClosed(transport.CloseNormal)
	c2.expect("Online 1")
}

func TestDisconnectUpdatesPresence(t *testing.T) {
	h := newHarness(t, Config{})
	c1 := h.connect()
	c1.send("Login Guest")
	c1.drainUntil("OnlinePlayers")
	c2 := h.connect()
	c2.send("Login Guest")
	c2.drainUntil("OnlinePlayers")
	c1.drainUntil("OnlinePlayers")

	c1.send("quit")
	c1.expectClosed(transport.CloseNormal)
	c2.expect("Online 1")
	c2.expect(`OnlinePlayers ["Guest2"]`)
}

func TestQuitIgnoresLaterLines(t *testing.T) {
	h := newHarness(t, Config{})
	c := h.connect()
	c.send("quit")
	c.send("PING")
	c.expectClosed(transport.CloseNormal)
	c.expectNothing()
}

func TestRegistration(t *testing.T) {
	h := newHarness(t, Config{})
	h.addPlayer("alice", false)
	c := h.connect()
	c.send("Register justausername")
	c.expect("Registration Error: Unknown format for username/email. Only [a-z][A-Z][0-9][_] allowed for username, it should be 4-16 characters and should start with letter")
	c.send("Register GuestPlayer test@example.com")
	c.expect("Registration Error: Can't register with guest in the name")
	c.send("Register a1ice test@example.com")
	c.expect("Registration Error: Username is already taken")
	c.send("Register newbie test@example.com")
	c.expect("Registered newbie. Check your email for password")
}

func TestPasswordCommands(t *testing.T) {
	h := newHarness(t, Config{})
	h.addPlayer("alice", false)
	c := h.connect()
	// Unknown names and wrong emails get the same reply, so it doesn't
	// reveal which accounts exist.
	c.send("SendResetToken nobody a@example.com")
	c.expect("Reset Token Error: Username or email address is invalid")
	c.send("SendResetToken alice wrong@example.com")
	c.expect("Reset Token Error: Username or email address is invalid")
	c.send("ResetPassword alice badtoken newpass1")
	c.expect("Wrong token")
	c.send("ResetPassword nobody badtoken newpass1")
	c.expect("Wrong token")

	c.send("Login alice password")
	c.drainUntil("OnlinePlayers")
	c.send("ChangePassword wrongold newpass1")
	c.expect("Wrong password")
	c.send("ChangePassword password newpass1")
	c.expect("Password changed")

	g := h.connect()
	g.send("Login Guest")
	g.drainUntil("OnlinePlayers")
	g.send("ChangePassword anything newpass1")
	g.expect("Wrong password")
}
