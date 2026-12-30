package session

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/games"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/players"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol/jsonproto"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

// A WebSocket client that chose JSON gets no text greeting: its first line
// is the reply to its first command.
func TestJSONConnectionHasNoGreeting(t *testing.T) {
	h := newHarness(t, Config{})
	fc := &fakeConn{lines: make(chan string, 100), closed: make(chan struct{}), framing: transport.TextFrames}
	fc.peer = h.m.Accept(fc)
	c := &client{t: t, conn: fc}
	c.send(`{"cmd":"session.ping","id":1}`)
	if got := c.recv(); !strings.HasPrefix(got, `{"evt":"ack","id":1,"ts":`) {
		t.Errorf("first line %q, want the ping's ack", got)
	}
}

// Telnet switches to JSON with "Protocol json"; OK is the last text line.
func TestTelnetSwitchesToJSON(t *testing.T) {
	h := newHarness(t, Config{})
	c := h.connect()
	c.send("Protocol json")
	c.expect("OK")
	c.send("PING")
	if got := c.recv(); !strings.HasPrefix(got, `{"evt":"error","code":"INVALID_JSON",`) {
		t.Errorf("text after the switch: %q, want INVALID_JSON", got)
	}
	c.send(`{"cmd":"session.ping","id":"p"}`)
	if got := c.recv(); !strings.HasPrefix(got, `{"evt":"ack","id":"p",`) {
		t.Errorf("got %q, want the ping's ack", got)
	}
}

// A WebSocket client chooses JSON when connecting, not later.
func TestWebSocketCannotSwitchToJSON(t *testing.T) {
	h := newHarness(t, Config{})
	fc := &fakeConn{lines: make(chan string, 100), closed: make(chan struct{}), framing: transport.BinaryFrames}
	fc.peer = h.m.Accept(fc)
	c := &client{t: t, conn: fc}
	c.expect("Welcome!")
	c.expect("Login or Register")
	c.send("Protocol json")
	c.expect("NOK")
	c.send("PING")
	c.expect("OK")
}

// noTS drops the time stamp, which tests can't predict.
func noTS(line string) string { return reTS.ReplaceAllString(line, "}") }

var reTS = regexp.MustCompile(`,"ts":[0-9]+}$`)

func (c *client) expectJSON(want string) {
	c.t.Helper()
	if got := noTS(c.recv()); got != want {
		c.t.Errorf("got  %s\nwant %s", got, want)
	}
}

// connectJSON opens a JSON WebSocket connection and sends session.init.
func (h *harness) connectJSON() *client {
	h.t.Helper()
	fc := &fakeConn{lines: make(chan string, 100), closed: make(chan struct{}), framing: transport.TextFrames}
	fc.peer = h.m.Accept(fc)
	for _, s := range h.m.snapshot() {
		if s.conn == fc.peer.(connection) {
			fc.session = s
		}
	}
	c := &client{t: h.t, conn: fc}
	c.send(`{"cmd":"session.init","id":0,"version":"1.0","client_name":"test","client_version":"1"}`)
	c.expectJSON(`{"evt":"ack","id":0,"server":"` + jsonproto.Server + `","version":"1.0"}`)
	return c
}

func (h *harness) accessToken(name string) string {
	h.t.Helper()
	record, err := h.store.ByName(h.t.Context(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	pair, err := h.m.auth.IssueTokens(h.t.Context(), record.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	return pair.AccessToken
}

func TestJSONTokenLogin(t *testing.T) {
	h := newHarness(t, Config{})
	h.addPlayer("alice", true)
	c := h.connectJSON()
	c.send(`{"cmd":"session.login","id":1,"token":"` + h.accessToken("alice") + `"}`)
	c.expectJSON(`{"evt":"ack","id":1}`)
	c.expectJSON(`{"evt":"session.welcome","username":"alice","roles":["mod"],"games":[],"private_rooms":[]}`)
	c.expectJSON(`{"evt":"seek.list","seeks":[]}`)
	c.expectJSON(`{"evt":"game.list","games":[]}`)
	c.expectJSON(`{"evt":"session.online","count":1,"usernames":["alice"]}`)
	c.send(`{"cmd":"session.login","id":2,"token":"x"}`)
	c.expectJSON(`{"evt":"error","id":2,"code":"ALREADY_LOGGED_IN","message":"Already logged in"}`)
}

func TestJSONGuestLogin(t *testing.T) {
	h := newHarness(t, Config{})
	guest := h.m.players.Guest("abcdefghijklmnopqrst")
	c := h.connectJSON()
	c.send(`{"cmd":"session.login","id":1,"guest_token":"abcdefghijklmnopqrst"}`)
	c.expectJSON(`{"evt":"ack","id":1}`)
	c.expectJSON(`{"evt":"session.welcome","username":"` + guest.Name + `","roles":[],"games":[],"private_rooms":[]}`)
}

func TestJSONLoginFailures(t *testing.T) {
	h := newHarness(t, Config{})
	c := h.connectJSON()
	for i, login := range []string{`"token":"not-a-token"`, `"guest_token":"unknownunknownunknow"`} {
		c.send(fmt.Sprintf(`{"cmd":"session.login","id":%d,%s}`, i, login))
		c.expectJSON(fmt.Sprintf(`{"evt":"error","id":%d,"code":"AUTH_FAILED","message":"Unknown, expired or revoked token"}`, i))
	}
	// An unknown guest token must not have made a guest.
	if p := h.m.players.GuestByToken("unknownunknownunknow"); p != nil {
		t.Errorf("unknown guest token made %s", p.Name)
	}
}

// The spec's command order: session.init, then session.login, then the rest.
func TestJSONCommandOrder(t *testing.T) {
	h := newHarness(t, Config{})
	fc := &fakeConn{lines: make(chan string, 100), closed: make(chan struct{}), framing: transport.TextFrames}
	fc.peer = h.m.Accept(fc)
	c := &client{t: t, conn: fc}
	c.send(`{"cmd":"session.login","id":1,"token":"x"}`)
	c.expectJSON(`{"evt":"error","id":1,"code":"INIT_REQUIRED","message":"Send session.init first"}`)
	c.send(`{"cmd":"session.ping","id":2}`)
	c.expectJSON(`{"evt":"ack","id":2}`)
	c.send(`{"cmd":"session.init","id":3,"version":"1.7","client_name":"test","client_version":"1"}`)
	c.expectJSON(`{"evt":"ack","id":3,"server":"` + jsonproto.Server + `","version":"1.0"}`)
	c.send(`{"cmd":"session.init","id":4,"version":"1.0","client_name":"test","client_version":"1"}`)
	c.expectJSON(`{"evt":"error","id":4,"code":"ALREADY_INITIALIZED","message":"session.init was already sent"}`)
}

func TestJSONUnsupportedVersionCloses(t *testing.T) {
	h := newHarness(t, Config{})
	fc := &fakeConn{lines: make(chan string, 100), closed: make(chan struct{}), framing: transport.TextFrames}
	fc.peer = h.m.Accept(fc)
	c := &client{t: t, conn: fc}
	c.send(`{"cmd":"session.init","id":1,"version":"2.0","client_name":"test","client_version":"1"}`)
	c.expectJSON(`{"evt":"error","id":1,"code":"UNSUPPORTED_VERSION","message":"This server speaks JSON protocol version 1"}`)
	c.expectClosed(transport.CloseNormal)
}

// JSON logins replace no one; a text login still replaces every connection.
func TestJSONLoginsShareThePlayer(t *testing.T) {
	h := newHarness(t, Config{})
	h.addPlayer("alice", false)
	var json []*client
	for range 2 {
		c := h.connectJSON()
		c.send(`{"cmd":"session.login","id":1,"token":"` + h.accessToken("alice") + `"}`)
		c.expectJSON(`{"evt":"ack","id":1}`)
		c.drainUntil(`{"evt":"session.online"`)
		json = append(json, c)
	}
	json[0].send(`{"cmd":"session.ping","id":9}`)
	json[0].drainUntil(`{"evt":"ack","id":9,`) // after the second login's session.online
	// JSON takes precedence: a text login is refused while one is open.
	text := h.connect()
	text.send("Login alice password")
	text.drainUntil("Message You are logged in on another client. Log out there first")
	text.expectClosed(transport.CloseNormal)
	json[0].send(`{"cmd":"session.ping","id":10}`)
	json[0].drainUntil(`{"evt":"ack","id":10,`)
}

// A JSON login closes the player's text connection.
func TestJSONLoginClosesText(t *testing.T) {
	h := newHarness(t, Config{AllowMultipleSessions: true})
	h.addPlayer("alice", false)
	text := h.connect()
	text.send("Login alice password")
	text.drainUntil("Welcome alice!")
	h.jsonLogin("alice")
	text.drainUntil("Message You've logged in from another window. Disconnecting")
	text.expectClosed(transport.CloseKicked)
}

// A text player's seek reaches a JSON player as a seek record, and the
// JSON player can list seeks and games.
func TestJSONSeesTextSeeks(t *testing.T) {
	h := newHarness(t, Config{})
	h.m.players.Guest("abcdefghijklmnopqrst")
	j := h.connectJSON()
	j.send(`{"cmd":"session.login","id":1,"guest_token":"abcdefghijklmnopqrst"}`)
	j.drainUntil(`{"evt":"session.online"`)
	text := h.connect()
	text.send("Login Guest")
	text.drainUntil("OnlinePlayers")
	text.send("Seek 5 600 30 W 4 21 1 0 0 ")
	text.drainUntil("Seek new")

	record := `"seek":1,"player":{"username":"Guest2","is_bot":false},"size":5,"time":600000,"increment":30000,` +
		`"color":"white","half_komi":4,"pieces":21,"capstones":1,"rated":true,"tournament":false,"opening":"swap",` +
		`"increment_scales":false,"one_game_per_opponent":false`
	if got := noTS(j.drainUntil(`{"evt":"seek.added"`)); got != `{"evt":"seek.added",`+record+`}` {
		t.Errorf("got %s", got)
	}
	j.send(`{"cmd":"seek.list","id":2}`)
	j.expectJSON(`{"evt":"ack","id":2}`)
	j.expectJSON(`{"evt":"seek.list","seeks":[{` + record + `}]}`)
	j.send(`{"cmd":"game.list","id":3}`)
	j.expectJSON(`{"evt":"ack","id":3}`)
	j.expectJSON(`{"evt":"game.list","games":[]}`)
}

// jsonLogin connects over JSON and logs in as the registered player name,
// or with no name, as a new guest.
func (h *harness) jsonLogin(name string) *client {
	h.t.Helper()
	c := h.connectJSON()
	if name == "" {
		token := fmt.Sprintf("guest%015d", h.m.nextID.Load())
		h.m.players.Guest(token)
		c.send(`{"cmd":"session.login","id":"l","guest_token":"` + token + `"}`)
	} else {
		c.send(`{"cmd":"session.login","id":"l","token":"` + h.accessToken(name) + `"}`)
	}
	c.expectJSON(`{"evt":"ack","id":"l"}`)
	c.drainUntil(`{"evt":"session.online"`)
	return c
}

func TestJSONCreateAndCancelSeeks(t *testing.T) {
	h := newHarness(t, Config{})
	h.addPlayer("alice", false)
	a := h.jsonLogin("alice")
	for i := range 2 {
		a.send(fmt.Sprintf(`{"cmd":"seek.create","id":%d,"size":5,"time":600000,"increment":30000}`, i))
		a.expectJSON(fmt.Sprintf(`{"evt":"ack","id":%d,"seek":%d}`, i, i+1))
		if got := a.drainUntil(`{"evt":"seek.added"`); !strings.Contains(got, fmt.Sprintf(`"seek":%d,"player":{"username":"alice"`, i+1)) {
			t.Errorf("got %s", got)
		}
	}
	if n := len(h.m.seeks.List()); n != 2 {
		t.Fatalf("%d seeks, want 2: a player may have several", n)
	}
	a.send(`{"cmd":"seek.cancel","id":5,"seek":1}`)
	a.expectJSON(`{"evt":"ack","id":5}`)
	a.expectJSON(`{"evt":"seek.removed","seek":1}`)
	a.send(`{"cmd":"seek.cancel","id":6,"seek":1}`)
	a.expectJSON(`{"evt":"error","id":6,"code":"NOT_FOUND","message":"no such seek"}`)

	g := h.jsonLogin("")
	g.send(`{"cmd":"seek.cancel","id":7,"seek":2}`)
	g.expectJSON(`{"evt":"error","id":7,"code":"PERMISSION_DENIED","message":"not your seek"}`)
}

func TestJSONSeekRefusals(t *testing.T) {
	h := newHarness(t, Config{})
	g := h.jsonLogin("")
	for _, tt := range []struct{ data, want string }{
		{`"rated":true`, `"code":"PERMISSION_DENIED","message":"Guests can't post rated seeks"`},
		{`"tournament":true`, `"code":"PERMISSION_DENIED","message":"Guests and bots can't post tournament seeks"`},
		{`"opponent":"nobody"`, `"code":"NOT_FOUND","message":"No such player: nobody"`},
		{`"time":1500`, `"code":"INVALID_FIELD","message":"Missing or wrong field: time","field":"time"`},
	} {
		g.send(`{"cmd":"seek.create","id":1,"size":5,"time":60000,` + tt.data + `}`)
		g.expectJSON(`{"evt":"error","id":1,` + tt.want + `}`)
	}
	// A guest's seek is unrated unless asked otherwise.
	g.send(`{"cmd":"seek.create","id":2,"size":5,"time":60000}`)
	g.expectJSON(`{"evt":"ack","id":2,"seek":1}`)
	if got := g.drainUntil(`{"evt":"seek.added"`); !strings.Contains(got, `"rated":false`) {
		t.Errorf("guest seek %s, want unrated", got)
	}
	// Nobody could accept a seek addressed to its creator.
	h.addPlayer("alice", false)
	a := h.jsonLogin("alice")
	a.send(`{"cmd":"seek.create","id":3,"size":5,"time":60000,"opponent":"ALICE"}`)
	a.expectJSON(`{"evt":"error","id":3,"code":"INVALID_FIELD","message":"You can't address a seek to yourself","field":"opponent"}`)
}

// An unrated player's seek shows as unrated, as their games are, even if
// it asks to be rated.
func TestJSONUnratedPlayerSeek(t *testing.T) {
	h := newHarness(t, Config{})
	h.addPlayer("bobby", false)
	h.store.SetFlag(t.Context(), "bobby", players.FlagUnrated, true)
	b := h.jsonLogin("bobby")
	b.send(`{"cmd":"seek.create","id":1,"size":5,"time":60000,"rated":true}`)
	b.expectJSON(`{"evt":"ack","id":1,"seek":1}`)
	if got := b.drainUntil(`{"evt":"seek.added"`); !strings.Contains(got, `"rated":false`) {
		t.Errorf("unrated player's seek %s, want rated false", got)
	}
}

// A JSON seek for a named opponent reaches only the two of them on JSON;
// text clients see every seek, as they always have.
func TestJSONSeekForOpponent(t *testing.T) {
	h := newHarness(t, Config{})
	h.addPlayer("alice", false)
	h.addPlayer("bob", false)
	h.addPlayer("carol", false)
	a, b, c := h.jsonLogin("alice"), h.jsonLogin("bob"), h.jsonLogin("carol")
	text := h.connect()
	text.send("Login Guest")
	text.drainUntil("OnlinePlayers")
	for _, x := range []*client{a, b, c} {
		x.settle()
	}
	a.send(`{"cmd":"seek.create","id":1,"size":5,"time":60000,"opponent":"bob"}`)
	a.expectJSON(`{"evt":"ack","id":1,"seek":1}`)
	a.drainUntil(`{"evt":"seek.added"`)
	if got := b.drainUntil(`{"evt":"seek.added"`); !strings.Contains(got, `"opponent":"bob"`) {
		t.Errorf("bob got %s", got)
	}
	text.drainUntil("Seek new 1 alice")
	c.send(`{"cmd":"seek.list","id":2}`)
	c.expectJSON(`{"evt":"ack","id":2}`)
	c.expectJSON(`{"evt":"seek.list","seeks":[]}`)
	c.send(`{"cmd":"seek.accept","id":3,"seek":1}`)
	c.expectJSON(`{"evt":"error","id":3,"code":"PERMISSION_DENIED","message":"seek is for another player"}`)
}

func TestJSONAcceptSeek(t *testing.T) {
	h := newHarness(t, Config{})
	a, b := h.jsonLogin(""), h.jsonLogin("")
	a.settle()
	a.send(`{"cmd":"seek.create","id":1,"size":5,"time":60000}`)
	a.expectJSON(`{"evt":"ack","id":1,"seek":1}`)
	b.drainUntil(`{"evt":"seek.added"`)
	b.send(`{"cmd":"seek.accept","id":2,"seek":1}`)
	b.expectJSON(`{"evt":"ack","id":2,"game":1}`)
	b.drainUntil(`{"evt":"game.added","game":1,`)
	// A JSON player can be in several games; a text one only one.
	a.settle()
	a.send(`{"cmd":"seek.create","id":3,"size":5,"time":60000}`)
	a.expectJSON(`{"evt":"ack","id":3,"seek":2}`)
	c := h.jsonLogin("")
	c.send(`{"cmd":"seek.accept","id":4,"seek":2}`)
	c.expectJSON(`{"evt":"ack","id":4,"game":2}`)
	a.settle()
	a.send(`{"cmd":"seek.create","id":5,"size":5,"time":60000}`)
	a.expectJSON(`{"evt":"ack","id":5,"seek":3}`)
	text := h.connect()
	text.send("Login Guest")
	text.drainUntil("Welcome ")
	text.send("Accept 3")
	text.drainUntil("Game Start 3 ")
	a.settle()
	a.send(`{"cmd":"seek.create","id":6,"size":5,"time":60000}`)
	a.expectJSON(`{"evt":"ack","id":6,"seek":4}`)
	text.send("Accept 4")
	text.drainUntil("NOK")
}

// A JSON player's seeks stay while any connection of theirs is open.
func TestJSONSeeksGoWithTheLastConnection(t *testing.T) {
	h := newHarness(t, Config{})
	h.addPlayer("alice", false)
	first, second := h.jsonLogin("alice"), h.jsonLogin("alice")
	first.settle()
	first.send(`{"cmd":"seek.create","id":1,"size":5,"time":60000}`)
	first.expectJSON(`{"evt":"ack","id":1,"seek":1}`)
	first.conn.peer.Closed()
	<-first.conn.session.Done()
	if n := len(h.m.seeks.List()); n != 1 {
		t.Fatalf("%d seeks after the first connection closed, want 1", n)
	}
	second.conn.peer.Closed()
	<-second.conn.session.Done()
	if n := len(h.m.seeks.List()); n != 0 {
		t.Errorf("%d seeks after the last connection closed, want 0", n)
	}
}

// finishedGame records a finished game in the history and returns its ID.
func (h *harness) finishedGame(white, black string, settings games.Row, result string) int {
	h.t.Helper()
	store := games.NewStore(h.gamesDB)
	settings.White, settings.Black, settings.Date = white, black, time.Now()
	id, err := store.Insert(h.t.Context(), settings)
	if err != nil {
		h.t.Fatal(err)
	}
	if result != "" {
		if err := store.Finish(h.t.Context(), id, "", result); err != nil {
			h.t.Fatal(err)
		}
	}
	return id
}

var row6 = games.Row{Size: 6, Time: 900, Increment: 15, Komi: 4, Pieces: 30, Capstones: 1, Opening: "swap"}

func TestJSONRematch(t *testing.T) {
	h := newHarness(t, Config{})
	for _, name := range []string{"alice", "bob", "carol"} {
		h.addPlayer(name, false)
	}
	id := h.finishedGame("alice", "bob", row6, "R-0")
	a, b, c := h.jsonLogin("alice"), h.jsonLogin("bob"), h.jsonLogin("carol")
	for _, x := range []*client{a, b, c} {
		x.settle()
	}
	a.send(fmt.Sprintf(`{"cmd":"seek.rematch","id":1,"game":%d}`, id))
	a.expectJSON(`{"evt":"ack","id":1,"seek":1}`)
	// alice played white, so the rematch has her play black, against bob.
	want := fmt.Sprintf(`{"evt":"seek.added","seek":1,"player":%s,"size":6,"time":900000,`+
		`"increment":15000,"color":"black","half_komi":4,"pieces":30,"capstones":1,"rated":true,"tournament":false,"opening":"swap",`+
		`"increment_scales":false,"one_game_per_opponent":false,"opponent":"bob","rematch_of":%d}`, h.playerJSON("alice"), id)
	if got := noTS(b.drainUntil(`{"evt":"seek.added"`)); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	c.send(`{"cmd":"seek.list","id":2}`)
	c.expectJSON(`{"evt":"ack","id":2}`)
	c.expectJSON(`{"evt":"seek.list","seeks":[]}`)
	c.send(fmt.Sprintf(`{"cmd":"seek.rematch","id":3,"game":%d}`, id))
	c.expectJSON(`{"evt":"error","id":3,"code":"NOT_IN_GAME","message":"You didn't play that game"}`)

	// bob's rematch accepts alice's.
	b.send(fmt.Sprintf(`{"cmd":"seek.rematch","id":4,"game":%d}`, id))
	b.expectJSON(`{"evt":"ack","id":4,"game":2}`)
}

func TestJSONRematchRefusals(t *testing.T) {
	h := newHarness(t, Config{})
	h.addPlayer("alice", false)
	playing := h.finishedGame("alice", "bob", row6, "")
	withGuest := h.finishedGame("alice", "Guest9", row6, "0-R")
	a := h.jsonLogin("alice")
	for _, tt := range []struct {
		game int
		want string
	}{
		{999, `"code":"NOT_FOUND","message":"No such finished game"`},
		{playing, `"code":"NOT_FOUND","message":"No such finished game"`},
		{withGuest, `"code":"NOT_FOUND","message":"That guest is gone"`},
	} {
		a.send(fmt.Sprintf(`{"cmd":"seek.rematch","id":1,"game":%d}`, tt.game))
		a.expectJSON(`{"evt":"error","id":1,` + tt.want + `}`)
	}
}

// playerJSON is name's player record, with the rating the server would
// show now.
func (h *harness) playerJSON(name string) string {
	h.t.Helper()
	r, err := h.m.games.Rating(h.t.Context(), h.m.players.Lookup(name))
	if err != nil {
		h.t.Fatal(err)
	}
	if r == 0 {
		return `{"username":"` + name + `","is_bot":false}`
	}
	return fmt.Sprintf(`{"username":"%s","is_bot":false,"rating":%d}`, name, r)
}

// Both players hear of a new game with session.games, and the connections
// that started it follow it. Anyone can sync a game; only its players attach.
func TestJSONAttachGame(t *testing.T) {
	h := newHarness(t, Config{})
	for _, name := range []string{"alice", "bob", "carol"} {
		h.addPlayer(name, false)
	}
	a, b, c := h.jsonLogin("alice"), h.jsonLogin("bob"), h.jsonLogin("carol")
	for _, x := range []*client{a, b, c} {
		x.settle()
	}
	a.send(`{"cmd":"seek.create","id":1,"size":5,"time":60000,"color":"white"}`)
	a.expectJSON(`{"evt":"ack","id":1,"seek":1}`)
	b.drainUntil(`{"evt":"seek.added"`)
	b.send(`{"cmd":"seek.accept","id":2,"seek":1}`)
	b.expectJSON(`{"evt":"ack","id":2,"game":1}`)
	start := fmt.Sprintf(`{"evt":"game.start","game":1,"white":%s,"black":%s,%%s"size":5,"time":60000,"increment":0,"half_komi":0,`+
		`"pieces":21,"capstones":1,"rated":true,"tournament":false,"opening":"swap","increment_scales":false,"moves":[]}`,
		h.playerJSON("alice"), h.playerJSON("bob"))
	state := `{"evt":"game.state","game":1,"ply":0,"change":"sync","tps":"x5/x5/x5/x5/x5 1 1","turn":"white",` +
		`"white_time":60000,"black_time":60000,"clock_running":false}`
	// The connections that accepted and posted the seek follow the game at once.
	for x, color := range map[*client]string{a: "white", b: "black"} {
		if got := noTS(x.drainUntil(`{"evt":"session.games"`)); got != `{"evt":"session.games","games":[1]}` {
			t.Errorf("got %s", got)
		}
		x.expectJSON(fmt.Sprintf(start, `"color":"`+color+`",`))
		x.expectJSON(state)
	}
	// Attaching again sends the game again.
	a.send(`{"cmd":"game.attach","id":3,"game":1}`)
	a.expectJSON(`{"evt":"ack","id":3}`)
	a.expectJSON(fmt.Sprintf(start, `"color":"white",`))
	a.expectJSON(state)

	c.settle()
	c.send(`{"cmd":"game.attach","id":4,"game":1}`)
	c.expectJSON(`{"evt":"error","id":4,"code":"NOT_IN_GAME","message":"You are not playing in that game"}`)
	c.send(`{"cmd":"game.attach","id":5,"game":99}`)
	c.expectJSON(`{"evt":"error","id":5,"code":"NOT_FOUND","message":"No such game in progress"}`)
	c.send(`{"cmd":"game.sync","id":6,"game":1}`)
	c.expectJSON(`{"evt":"ack","id":6}`)
	c.expectJSON(fmt.Sprintf(start, ""))
	c.expectJSON(state)

	a.send(`{"cmd":"game.detach","id":7,"game":1}`)
	a.expectJSON(`{"evt":"ack","id":7}`)
	a.send(`{"cmd":"game.detach","id":8,"game":1}`)
	a.expectJSON(`{"evt":"error","id":8,"code":"GAME_NOT_ATTACHED","message":"not attached to this game"}`)
	// A finished game detached everyone already.
	done := h.finishedGame("alice", "bob", row6, "R-0")
	a.send(fmt.Sprintf(`{"cmd":"game.detach","id":9,"game":%d}`, done))
	a.expectJSON(`{"evt":"ack","id":9}`)
	a.send(`{"cmd":"game.detach","id":10,"game":999}`)
	a.expectJSON(`{"evt":"error","id":10,"code":"NOT_FOUND","message":"No such game"}`)

	// A new connection's welcome lists the game.
	again := h.connectJSON()
	again.send(fmt.Sprintf(`{"cmd":"session.login","id":2,"token":%q}`, h.accessToken("alice")))
	if got := again.drainUntil(`{"evt":"session.welcome"`); !strings.Contains(got, `"games":[1]`) {
		t.Errorf("welcome %s", got)
	}
}

// A JSON game from the first move to a resignation, with the refusals a
// player can get on the way.
func TestJSONPlayGame(t *testing.T) {
	h := newHarness(t, Config{})
	for _, name := range []string{"alice", "bob", "carol"} {
		h.addPlayer(name, false)
	}
	a, b, c := h.jsonLogin("alice"), h.jsonLogin("bob"), h.jsonLogin("carol")
	for _, x := range []*client{a, b, c} {
		x.settle()
	}
	a.send(`{"cmd":"seek.create","id":1,"size":5,"time":60000,"color":"white"}`)
	a.expectJSON(`{"evt":"ack","id":1,"seek":1}`)
	b.drainUntil(`{"evt":"seek.added"`)
	b.send(`{"cmd":"seek.accept","id":2,"seek":1}`)
	b.expectJSON(`{"evt":"ack","id":2,"game":1}`)
	for _, x := range []*client{a, b} {
		x.drainUntil(`{"evt":"game.state"`)
		x.settle()
	}
	moved := func(x *client, ply int, last string) {
		t.Helper()
		prefix := fmt.Sprintf(`{"evt":"game.state","game":1,"ply":%d,"change":"move","last":%q,`, ply, last)
		if got := x.recv(); !strings.HasPrefix(got, prefix) {
			t.Errorf("got %s, want %s...", got, prefix)
		}
	}

	a.send(`{"cmd":"game.move","id":3,"game":1,"move":"a1"}`)
	a.expectJSON(`{"evt":"ack","id":3}`)
	moved(a, 1, "a1")
	moved(b, 1, "a1")
	a.send(`{"cmd":"game.move","id":4,"game":1,"move":"b1"}`)
	a.expectJSON(`{"evt":"error","id":4,"code":"NOT_YOUR_TURN","message":"Not your turn"}`)
	b.send(`{"cmd":"game.move","id":5,"game":1,"move":"E5"}`)
	b.expectJSON(`{"evt":"error","id":5,"code":"INVALID_FIELD","message":"Missing or wrong field: move","field":"move"}`)
	b.send(`{"cmd":"game.move","id":6,"game":1,"move":"Fe5"}`)
	b.expectJSON(`{"evt":"ack","id":6}`)
	moved(b, 2, "e5")
	moved(a, 2, "e5")
	a.send(`{"cmd":"game.move","id":7,"game":1,"move":"e5-*"}`)
	a.expectJSON(`{"evt":"error","id":7,"code":"ILLEGAL_MOVE","message":"That move doesn't flatten a wall"}`)

	other := h.jsonLogin("alice")
	for _, x := range []*client{a, b, c, other} {
		x.settle() // the new login's presence update
	}
	other.send(`{"cmd":"game.move","id":8,"game":1,"move":"e5-"}`)
	other.expectJSON(`{"evt":"error","id":8,"code":"GAME_NOT_ATTACHED","message":"not attached to this game"}`)
	c.send(`{"cmd":"game.move","id":9,"game":1,"move":"e5-"}`)
	c.expectJSON(`{"evt":"error","id":9,"code":"NOT_IN_GAME","message":"You are not playing in that game"}`)
	c.send(`{"cmd":"game.resign","id":10,"game":99}`)
	c.expectJSON(`{"evt":"error","id":10,"code":"NOT_FOUND","message":"No such game in progress"}`)

	a.send(`{"cmd":"game.move","id":11,"game":1,"move":"e5-"}`)
	a.expectJSON(`{"evt":"ack","id":11}`)
	moved(a, 3, "1e5-1")
	moved(b, 3, "1e5-1")
	a.send(`{"cmd":"game.withdraw_draw","id":12,"game":1}`)
	a.expectJSON(`{"evt":"error","id":12,"code":"NO_OPEN_OFFER","message":"No open offer"}`)
	a.send(`{"cmd":"game.offer_draw","id":13,"game":1}`)
	a.expectJSON(`{"evt":"ack","id":13}`)
	a.recv()
	if got := b.recv(); !strings.Contains(got, `"change":"draw_offer"`) || !strings.Contains(got, `"draw_offer":"alice"`) {
		t.Errorf("bob got %s, want alice's offer", got)
	}
	b.send(`{"cmd":"game.decline_draw","id":14,"game":1}`)
	b.expectJSON(`{"evt":"ack","id":14}`)
	if got := b.recv(); !strings.Contains(got, `"change":"draw_offer"`) || strings.Contains(got, `"draw_offer":"`) {
		t.Errorf("bob got %s, want the offer gone", got)
	}
	a.recv()

	b.send(`{"cmd":"game.resign","id":15,"game":1}`)
	b.expectJSON(`{"evt":"ack","id":15}`)
	b.expectJSON(`{"evt":"game.over","game":1,"result":"1-0","reason":"resign","winner":"alice"}`)
	a.expectJSON(`{"evt":"game.over","game":1,"result":"1-0","reason":"resign","winner":"alice"}`)
}

// A JSON observer gets the game so far, its changes, and its end, and can
// stop at any time, even after it has ended.
func TestJSONObserve(t *testing.T) {
	h := newHarness(t, Config{})
	for _, name := range []string{"alice", "bob", "carol"} {
		h.addPlayer(name, false)
	}
	a, b, c := h.jsonLogin("alice"), h.jsonLogin("bob"), h.jsonLogin("carol")
	for _, x := range []*client{a, b, c} {
		x.settle()
	}
	a.send(`{"cmd":"seek.create","id":1,"size":5,"time":60000,"color":"white"}`)
	a.expectJSON(`{"evt":"ack","id":1,"seek":1}`)
	b.drainUntil(`{"evt":"seek.added"`)
	b.send(`{"cmd":"seek.accept","id":2,"seek":1}`)
	b.expectJSON(`{"evt":"ack","id":2,"game":1}`)
	for _, x := range []*client{a, b, c} {
		x.settle()
	}

	a.send(`{"cmd":"game.observe","id":3,"game":1}`)
	a.expectJSON(`{"evt":"error","id":3,"code":"PERMISSION_DENIED","message":"You play in this game: attach to it instead"}`)
	c.send(`{"cmd":"game.observe","id":4,"game":99}`)
	c.expectJSON(`{"evt":"error","id":4,"code":"NOT_FOUND","message":"game can't be observed"}`)
	c.send(`{"cmd":"game.observe","id":5,"game":1}`)
	c.expectJSON(`{"evt":"ack","id":5}`)
	if got := c.recv(); !strings.HasPrefix(got, `{"evt":"game.start","game":1,"white":`) || strings.Contains(got, `"color"`) {
		t.Errorf("observer got %s, want game.start without a color", got)
	}
	c.drainUntil(`{"evt":"game.state","game":1,"ply":0,"change":"sync"`)

	a.send(`{"cmd":"game.move","id":6,"game":1,"move":"a1"}`)
	a.expectJSON(`{"evt":"ack","id":6}`)
	c.drainUntil(`{"evt":"game.state","game":1,"ply":1,"change":"move","last":"a1"`)
	b.drainUntil(`{"evt":"game.state","game":1,"ply":1`)
	b.send(`{"cmd":"game.resign","id":7,"game":1}`)
	b.expectJSON(`{"evt":"ack","id":7}`)
	if got := noTS(c.drainUntil(`{"evt":"game.over"`)); got != `{"evt":"game.over","game":1,"result":"1-0","reason":"resign","winner":"alice"}` {
		t.Errorf("observer got %s", got)
	}
	c.settle()
	c.send(`{"cmd":"game.unobserve","id":8,"game":1}`)
	c.expectJSON(`{"evt":"ack","id":8}`)
	c.send(`{"cmd":"game.unobserve","id":9,"game":99}`)
	c.expectJSON(`{"evt":"error","id":9,"code":"NOT_FOUND","message":"No such game"}`)
}

// A text client shows one game, so a player with several in progress can't
// log in on one, even with no JSON connection open.
func TestTextLoginRefusedWithSeveralGames(t *testing.T) {
	h := newHarness(t, Config{})
	h.addPlayer("alice", false)
	a := h.jsonLogin("alice")
	a.settle()
	for i, id := range []int{1, 2} {
		a.send(fmt.Sprintf(`{"cmd":"seek.create","id":%d,"size":5,"time":60000}`, id))
		a.expectJSON(fmt.Sprintf(`{"evt":"ack","id":%d,"seek":%d}`, id, id))
		x := h.jsonLogin("")
		x.send(fmt.Sprintf(`{"cmd":"seek.accept","id":1,"seek":%d}`, id))
		x.expectJSON(fmt.Sprintf(`{"evt":"ack","id":1,"game":%d}`, i+1))
		a.settle()
	}
	a.conn.peer.Closed()
	<-a.conn.session.Done()
	text := h.connect()
	text.send("Login alice password")
	text.drainUntil("Message You have several games in progress. Play them on a newer client")
	text.expectClosed(transport.CloseNormal)
}

// During a tournament game a player can't post seeks.
func TestJSONTournamentBlocksSeeks(t *testing.T) {
	h := newHarness(t, Config{})
	h.addPlayer("alice", false)
	h.addPlayer("bob", false)
	a, b := h.jsonLogin("alice"), h.jsonLogin("bob")
	a.settle()
	b.settle()
	a.send(`{"cmd":"seek.create","id":1,"size":5,"time":60000,"tournament":true}`)
	a.expectJSON(`{"evt":"ack","id":1,"seek":1}`)
	b.drainUntil(`{"evt":"seek.added"`)
	b.send(`{"cmd":"seek.accept","id":2,"seek":1}`)
	b.expectJSON(`{"evt":"ack","id":2,"game":1}`)
	a.settle()
	a.send(`{"cmd":"seek.create","id":3,"size":5,"time":60000}`)
	a.expectJSON(`{"evt":"error","id":3,"code":"TOURNAMENT_IN_PROGRESS","message":"You are in a tournament game"}`)
}
