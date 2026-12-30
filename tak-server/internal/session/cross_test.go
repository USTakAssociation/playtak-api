package session

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/players"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/game"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

// Cross-format tests (plan 6.8). Each scenario is played twice in a fresh
// harness: once against a player on the same format, once against one on
// the other. What a player sees must not depend on the opponent's format, so
// each player's transcript must be the same in both runs. Text against text
// is the frozen behaviour the Java server set, so the text transcripts need
// no hand-written golden lines.

// format is how a player connects: JSON, or text at a protocol version.
type format struct {
	json    bool
	version string // text only: "0" to "4"
}

func (f format) String() string {
	if f.json {
		return "json"
	}
	return "text" + f.version
}

var jsonFormat = format{json: true}

// textVersions are the text protocol versions whose lines differ.
var textVersions = []string{"0", "1", "2", "3", "4"}

// step is one action, in each format. who is 0 for white, 1 for black. An
// empty text or json means the action has no equivalent in that format.
type step struct {
	who        int
	text, json string        // json without "id"; game 1 is the only game
	wait       time.Duration // instead of an action
}

// mv is a move: text notation for text, PTN for JSON.
func mv(who int, text, ptn string) step {
	return step{who: who, text: "Game#1 " + text, json: `{"cmd":"game.move","game":1,"move":"` + ptn + `"}`}
}

// act is a game command with no fields but the game.
func act(who int, text, cmd string) step {
	return step{who: who, text: "Game#1 " + text, json: `{"cmd":"game.` + cmd + `","game":1}`}
}

type scenario struct {
	name     string
	cfg      game.Config
	seekText string // posted by white
	seekJSON string
	steps    []step
}

var (
	reTSField  = regexp.MustCompile(`,"ts":\d+`)
	reClocks   = regexp.MustCompile(`"(white|black)_time":\d+`)
	reTextTime = regexp.MustCompile(`^(Game#\d+ Time(ms)?) \d+ \d+$`)
	reGiven    = regexp.MustCompile(`^(Game#\d+ GivenTime \w+) \d+$`)
	reGivenJ   = regexp.MustCompile(`"(given_ms|amount|retry_ms)":\d+`)
	reCooldown = regexp.MustCompile(`again in \d+ seconds`)
)

// normalize masks clock readings, which depend on how many milliseconds
// passed between commands.
func normalize(line string) string {
	line = reTSField.ReplaceAllString(line, "")
	line = reClocks.ReplaceAllString(line, `"${1}_time":N`)
	line = reTextTime.ReplaceAllString(line, "$1 N N")
	line = reGiven.ReplaceAllString(line, "$1 N")
	line = reGivenJ.ReplaceAllString(line, `"$1":N`)
	return reCooldown.ReplaceAllString(line, "again in N seconds")
}

// collect returns every message until none arrives for a moment.
func (c *client) collect() []string {
	var out []string
	for {
		select {
		case l := <-c.conn.lines:
			out = append(out, normalize(l))
		case <-time.After(60 * time.Millisecond):
			return out
		}
	}
}

func (h *harness) loginFormat(f format, name string) *client {
	h.t.Helper()
	if f.json {
		return h.jsonLogin(name)
	}
	c := h.connect()
	if f.version != "" {
		c.send("Protocol " + f.version)
		c.expect("OK")
	}
	c.send("Login " + name + " password")
	c.drainUntil("OnlinePlayers")
	return c
}

// play runs s with white and black on the given formats, and two
// observers, text at observerVersion and JSON, who start watching once the
// game starts. It returns what white, black and each observer saw from the
// seek on.
func play(t *testing.T, s scenario, white, black format, observerVersion string) [4][]string {
	t.Helper()
	cfg := s.cfg
	if cfg.ReconnectTimeout == 0 {
		cfg = game.Config{ReconnectTimeout: time.Minute, CommandTimeout: 5 * time.Second}
	}
	h := newHarnessWithGames(t, Config{}, cfg)
	formats := [4]format{white, black, {version: observerVersion}, jsonFormat}
	names := [4]string{"alice", "bobby", "carol", "danny"}
	var c [4]*client
	for i, name := range names {
		h.addPlayer(name, false)
		c[i] = h.loginFormat(formats[i], name)
	}
	for _, x := range c {
		x.settle()
	}
	var logs [4][]string
	var ids [4]int
	collectBoth := func() {
		var got [4][]string
		done := make(chan int)
		for i := range c {
			go func() { got[i] = c[i].collect(); done <- i }()
		}
		for range c {
			<-done
		}
		for i := range c {
			logs[i] = append(logs[i], got[i]...)
		}
	}
	do := func(who int, text, json string) {
		t.Helper()
		if formats[who].json {
			if json == "" {
				t.Fatalf("no JSON form for %q", text)
			}
			ids[who]++
			c[who].send(strings.Replace(json, "{", fmt.Sprintf(`{"id":%d,`, ids[who]), 1))
		} else {
			if text == "" {
				t.Fatalf("no text form for %q", json)
			}
			c[who].send(text)
		}
		collectBoth()
	}
	do(0, s.seekText, s.seekJSON)
	do(1, "Accept 1", `{"cmd":"seek.accept","seek":1}`)
	do(2, "Observe 1", "")
	do(3, "", `{"cmd":"game.observe","game":1}`)
	for _, st := range s.steps {
		if st.wait > 0 {
			time.Sleep(st.wait)
			collectBoth()
			continue
		}
		do(st.who, st.text, st.json)
	}
	return logs
}

// diff reports the first difference between two transcripts.
func diff(t *testing.T, what string, want, got []string) {
	t.Helper()
	for i := range max(len(want), len(got)) {
		var w, g string
		if i < len(want) {
			w = want[i]
		}
		if i < len(got) {
			g = got[i]
		}
		if w != g {
			t.Errorf("%s: line %d differs\nsame format:  %s\nother format: %s\nwhole transcript against the other format:\n  %s",
				what, i, w, g, strings.Join(got, "\n  "))
			return
		}
	}
}

// runCross plays s for every text version, with text as white and as
// black, and checks both players' transcripts.
// Observers, text at the same version and JSON, must see the same in all
// four runs.
func runCross(t *testing.T, s scenario, versions []string) {
	t.Run(s.name, func(t *testing.T) {
		t.Parallel()
		for _, v := range versions {
			text := format{version: v}
			t.Run(text.String(), func(t *testing.T) {
				t.Parallel()
				textOnly := play(t, s, text, text, v)
				jsonOnly := play(t, s, jsonFormat, jsonFormat, v)
				mixed := play(t, s, text, jsonFormat, v)
				diff(t, "text white", textOnly[0], mixed[0])
				diff(t, "json black", jsonOnly[1], mixed[1])
				reversed := play(t, s, jsonFormat, text, v)
				diff(t, "json white", jsonOnly[0], reversed[0])
				diff(t, "text black", textOnly[1], reversed[1])
				for _, run := range []struct {
					name string
					logs [4][]string
				}{{"json players", jsonOnly}, {"text white, json black", mixed}, {"json white, text black", reversed}} {
					diff(t, "text observer, "+run.name, textOnly[2], run.logs[2])
					diff(t, "json observer, "+run.name, textOnly[3], run.logs[3])
				}
			})
		}
	})
}

const seek5Text = "Seek 5 600 30 W 0 21 1 0 0 "
const seek5JSON = `{"cmd":"seek.create","size":5,"time":600000,"increment":30000,"color":"white","pieces":21,"capstones":1}`

// roadMoves end in a white road on the a file. The first two plies place
// the opponent's piece.
var roadMoves = []step{
	mv(0, "P E5", "e5"), mv(1, "P A1", "a1"),
	mv(0, "P A2", "a2"), mv(1, "P E4", "Fe4"),
	mv(0, "P A3", "a3"), mv(1, "P E3", "e3"),
	mv(0, "P A4", "a4"), mv(1, "P E2", "e2"),
	mv(0, "P A5", "a5"),
}

// fill3 fills a 3x3 board with flats: white ends with 5, black with 4.
var fill3 = []step{
	mv(0, "P A1", "a1"), mv(1, "P C3", "c3"),
	mv(0, "P A2", "a2"), mv(1, "P A3", "a3"),
	mv(0, "P B1", "b1"), mv(1, "P B2", "b2"),
	mv(0, "P B3", "b3"), mv(1, "P C1", "c1"),
	mv(0, "P C2", "c2"),
}

// shuttle is n plies with no placement, each player moving one stone back
// and forth, after the two opening placements.
func shuttle(n int) []step {
	steps := []step{mv(0, "P E5", "e5"), mv(1, "P A1", "a1")}
	for i := range n {
		who, back := i%2, (i/2)%2 == 1
		switch {
		case who == 0 && !back:
			steps = append(steps, mv(0, "M A1 B1 1", "a1>"))
		case who == 0:
			steps = append(steps, mv(0, "M B1 A1 1", "b1<"))
		case !back:
			steps = append(steps, mv(1, "M E5 D5 1", "1e5<1"))
		default:
			steps = append(steps, mv(1, "M D5 E5 1", "d5>"))
		}
	}
	return steps
}

func TestCrossFormatGames(t *testing.T) {
	scenarios := []scenario{
		{name: "road", seekText: seek5Text, seekJSON: seek5JSON, steps: roadMoves},
		{name: "flats", seekText: "Seek 3 600 30 W 0 10 0 0 0 ",
			seekJSON: `{"cmd":"seek.create","size":3,"time":600000,"increment":30000,"color":"white","pieces":10,"capstones":0}`, steps: fill3},
		{name: "flat_tie", seekText: "Seek 3 600 30 W 2 10 0 0 0 ",
			seekJSON: `{"cmd":"seek.create","size":3,"time":600000,"increment":30000,"color":"white","half_komi":2,"pieces":10,"capstones":0}`, steps: fill3},
		{name: "resign", seekText: seek5Text, seekJSON: seek5JSON,
			steps: []step{mv(0, "P E5", "e5"), act(1, "Resign", "resign")}},
		{name: "draw_agreed", seekText: seek5Text, seekJSON: seek5JSON,
			steps: []step{mv(0, "P E5", "e5"), act(1, "OfferDraw", "offer_draw"), act(0, "OfferDraw", "offer_draw")}},
		{name: "draw_withdrawn", seekText: seek5Text, seekJSON: seek5JSON,
			steps: []step{mv(0, "P E5", "e5"), act(0, "OfferDraw", "offer_draw"), act(0, "RemoveDraw", "withdraw_draw"), act(1, "Resign", "resign")}},
		{name: "undo", seekText: seek5Text, seekJSON: seek5JSON, steps: []step{
			mv(0, "P E5", "e5"), mv(1, "P A1", "a1"),
			act(1, "RequestUndo", "request_undo"), act(0, "RequestUndo", "request_undo"), // undone
			act(1, "RequestUndo", "request_undo"), act(1, "RemoveUndo", "withdraw_undo"), // withdrawn
			mv(1, "P A1", "a1"), act(1, "RequestUndo", "request_undo"), mv(0, "P B1", "b1"), // a move cancels it
			act(0, "Resign", "resign"),
		}},
		{name: "give_time", seekText: seek5Text, seekJSON: seek5JSON, steps: []step{
			mv(0, "P E5", "e5"), act(0, "GiveTime", "give_time"), act(0, "GiveTime", "give_time"), act(1, "Resign", "resign"),
		}},
		{name: "no_progress", seekText: seek5Text, seekJSON: seek5JSON, steps: shuttle(50)},
	}
	for _, s := range scenarios {
		runCross(t, s, textVersions)
	}
}

// Losing on time, and abandoning, wait on real clocks, so they run once
// each, at the oldest and newest text versions.
func TestCrossFormatTimedEnds(t *testing.T) {
	runCross(t, scenario{name: "time", seekText: "Seek 5 1 0 W 0 21 1 0 0 ",
		seekJSON: `{"cmd":"seek.create","size":5,"time":1000,"increment":0,"color":"white","pieces":21,"capstones":1}`,
		steps:    []step{mv(0, "P E5", "e5"), mv(1, "P A1", "a1"), {wait: 1500 * time.Millisecond}}}, []string{"0", "4"})
}

// startCross starts a 5x5 game between alice (white) and bobby (black) on
// the given formats, and returns them with the game's opening messages read.
func startCross(h *harness, white, black format, seekJSON string) (w, b *client) {
	h.t.Helper()
	h.addPlayer("alice", false)
	h.addPlayer("bobby", false)
	w, b = h.loginFormat(white, "alice"), h.loginFormat(black, "bobby")
	w.settle()
	if white.json {
		w.send(strings.Replace(seekJSON, "{", `{"id":"s",`, 1))
	} else {
		w.send(seek5Text)
	}
	b.settle()
	if black.json {
		b.send(`{"cmd":"seek.accept","id":"a","seek":1}`)
	} else {
		b.send("Accept 1")
	}
	w.settle()
	b.settle()
	return w, b
}

var text4 = format{version: "4"}

func TestCrossDeclines(t *testing.T) {
	h := newHarness(t, Config{})
	w, b := startCross(h, text4, jsonFormat, seek5JSON)
	w.send("Game#1 P E5")
	w.settle()
	b.settle()
	w.send("Game#1 OfferDraw")
	w.expect("OK")
	b.settle()
	b.send(`{"cmd":"game.decline_draw","id":1,"game":1}`)
	b.expectJSON(`{"evt":"ack","id":1}`)
	// The spec's line: text clients never got RemoveDraw for their own offer.
	w.expect("Message bobby declined your draw offer")
	w.expectNothing()
	b.settle()
	b.send(`{"cmd":"game.decline_draw","id":3,"game":1}`)
	b.expectJSON(`{"evt":"error","id":3,"code":"NO_OPEN_OFFER","message":"No open offer"}`)

	w.send("Game#1 RequestUndo")
	w.expect("OK")
	b.settle()
	b.send(`{"cmd":"game.decline_undo","id":2,"game":1}`)
	b.expectJSON(`{"evt":"ack","id":2}`)
	w.expect("Message bobby declined your undo request")
	w.expectNothing()
}

func TestCrossDisconnects(t *testing.T) {
	// A text player drops and logs in again.
	h := newHarness(t, Config{})
	w, b := startCross(h, jsonFormat, text4, seek5JSON)
	b.send("quit")
	b.expectClosed(0)
	if got := noTS(w.drainUntil(`{"evt":"game.player_away"`)); got != `{"evt":"game.player_away","game":1,"username":"bobby","reconnect_ms":60000}` {
		t.Errorf("got %s", got)
	}
	b = h.loginFormat(text4, "bobby")
	if got := noTS(w.drainUntil(`{"evt":"game.player_back"`)); got != `{"evt":"game.player_back","game":1,"username":"bobby"}` {
		t.Errorf("got %s", got)
	}

	// A JSON player detaches and attaches again.
	h = newHarness(t, Config{})
	w, b = startCross(h, text4, jsonFormat, seek5JSON)
	b.send(`{"cmd":"game.detach","id":1,"game":1}`)
	b.expectJSON(`{"evt":"ack","id":1}`)
	w.expect("Message bobby has disconnected. They have 60 seconds to reconnect")
	b.send(`{"cmd":"game.attach","id":2,"game":1}`)
	b.expectJSON(`{"evt":"ack","id":2}`)
	w.expect("Message bobby has reconnected.")
}

func TestCrossAbandon(t *testing.T) {
	cfg := game.Config{ReconnectTimeout: 200 * time.Millisecond, CommandTimeout: 5 * time.Second}
	h := newHarnessWithGames(t, Config{}, cfg)
	w, b := startCross(h, text4, jsonFormat, seek5JSON)
	b.conn.Close(0)
	w.drainUntil("Game#1 Abandoned. bobby quit")
	waitForResult(t, h, 1, "1-0")

	h = newHarnessWithGames(t, Config{}, cfg)
	w, b = startCross(h, jsonFormat, text4, seek5JSON)
	b.send("quit")
	if got := noTS(w.drainUntil(`{"evt":"game.over"`)); got != `{"evt":"game.over","game":1,"result":"1-0","reason":"abandon","winner":"alice"}` {
		t.Errorf("got %s", got)
	}
}

func TestCrossBan(t *testing.T) {
	// A text admin bans a JSON player in a game with a text player.
	h := newHarness(t, Config{})
	h.addPlayer("admin", false)
	h.store.SetFlag(t.Context(), "admin", players.FlagAdmin, true)
	w, b := startCross(h, text4, jsonFormat, seek5JSON)
	ad := loginAs(h, "admin")
	w.settle()
	b.settle()
	ad.send("sudo ban bobby spam")
	b.expectFarewell(transport.CloseBanned, `{"evt":"session.closed","reason":"banned","message":"You have been banned. Reason: spam"}`)
	w.drainUntil("Game#1 Over 1-0")

	// A JSON admin bans a text player in a game with a JSON player.
	h = newHarness(t, Config{})
	h.addPlayer("admin", false)
	h.store.SetFlag(t.Context(), "admin", players.FlagAdmin, true)
	w, b = startCross(h, jsonFormat, text4, seek5JSON)
	adj := h.jsonLogin("admin")
	w.settle()
	adj.settle()
	adj.send(`{"cmd":"admin.ban","id":1,"username":"bobby","reason":"spam"}`)
	adj.expectJSON(`{"evt":"ack","id":1}`)
	b.expectClosed(transport.CloseBanned)
	if got := noTS(w.drainUntil(`{"evt":"game.over"`)); got != `{"evt":"game.over","game":1,"result":"1-0","reason":"ban","winner":"alice"}` {
		t.Errorf("got %s", got)
	}
}

// Two of alice's tabs move at once against a text player: one move is
// played, the other gets NOT_YOUR_TURN, and bobby sees it once.
func TestCrossTabsRace(t *testing.T) {
	h := newHarness(t, Config{})
	w, b := startCross(h, jsonFormat, text4, seek5JSON)
	tab := h.jsonLogin("alice")
	tab.send(`{"cmd":"game.attach","id":"t","game":1}`)
	w.settle()
	tab.settle()
	b.settle()
	replies := make(chan string, 2)
	for _, c := range []*client{w, tab} {
		go func() {
			c.send(`{"cmd":"game.move","id":9,"game":1,"move":"e5"}`)
			for {
				if l := noTS(c.recv()); strings.Contains(l, `"id":9`) {
					replies <- l
					return
				}
			}
		}()
	}
	got := []string{<-replies, <-replies}
	slices.Sort(got)
	if want := []string{`{"evt":"ack","id":9}`, `{"evt":"error","id":9,"code":"NOT_YOUR_TURN","message":"Not your turn"}`}; !slices.Equal(got, want) {
		t.Errorf("replies %v, want %v", got, want)
	}
	moves := 0
	for _, l := range b.collect() {
		if strings.HasPrefix(l, "Game#1 P ") {
			moves++
		}
	}
	if moves != 1 {
		t.Errorf("bobby saw the move %d times", moves)
	}
}

// The text Online count and JSON session.online agree, and list text
// players too.
func TestCrossLobby(t *testing.T) {
	h := newHarness(t, Config{})
	h.addPlayer("alice", false)
	h.addPlayer("bobby", false)
	a := h.jsonLogin("alice")
	b := h.loginFormat(text4, "bobby")
	if got := noTS(a.drainUntil(`{"evt":"session.online"`)); got != `{"evt":"session.online","count":2,"usernames":["alice","bobby"]}` {
		t.Errorf("json got %s", got)
	}
	b.send("quit")
	b.expectClosed(0)
	if got := noTS(a.drainUntil(`{"evt":"session.online"`)); got != `{"evt":"session.online","count":1,"usernames":["alice"]}` {
		t.Errorf("json got %s", got)
	}
	b = h.connect()
	b.send("Login bobby password")
	b.drainUntil("Online ")
	b.expect(`OnlinePlayers ["alice", "bobby"]`)
}

// A Double Black Stack seek from a JSON player is hidden from text
// Protocol 0 to 3, which can't accept it either, and shown to Protocol 4.
// A Protocol 3 login while the player has such a game in progress gets a
// message instead of the game.
func TestCrossVersionGating(t *testing.T) {
	h := newHarness(t, Config{})
	for _, name := range []string{"alice", "bobby", "carol"} {
		h.addPlayer(name, false)
	}
	a := h.jsonLogin("alice")
	old, v4 := h.loginFormat(format{version: "3"}, "bobby"), h.loginFormat(text4, "carol")
	a.settle()
	old.settle()
	v4.settle()
	a.send(`{"cmd":"seek.create","id":1,"size":5,"time":600000,"color":"white","opening":"double_black_stack"}`)
	a.expectJSON(`{"evt":"ack","id":1,"seek":1}`)
	if got := v4.recv(); !strings.HasPrefix(got, "Seek new 1 alice 5 600 0 ") {
		t.Errorf("Protocol 4 got %q", got)
	}
	old.expectNothing()
	old.send("Accept 1")
	old.expect("NOK")

	v4.send("Accept 1")
	v4.drainUntil("Game Start")
	a.settle()
	// carol leaves the JSON-only game on text, then comes back on Protocol 3.
	v4.send("quit")
	v4.expectClosed(0)
	a.drainUntil(`{"evt":"game.player_away"`)
	back := h.connect()
	back.send("Protocol 3")
	back.expect("OK")
	back.send("Login carol password")
	back.drainUntil("Message You have a game in progress that needs a newer client")
	for _, l := range back.collect() {
		if strings.HasPrefix(l, "Game Start") {
			t.Errorf("Protocol 3 was sent the game: %q", l)
		}
	}
	for _, l := range a.collect() {
		if strings.Contains(l, "game.player_back") {
			t.Errorf("alice saw carol come back on a client that can't show the game: %s", l)
		}
	}
}

// A JSON rematch offer reaches the text opponent as a seek, and they accept
// it as one. JSON bystanders don't see it; text ones see every seek, as the
// Java server sent them.
func TestCrossRematch(t *testing.T) {
	h := newHarness(t, Config{})
	for _, name := range []string{"alice", "bobby", "carol"} {
		h.addPlayer(name, false)
	}
	id := h.finishedGame("alice", "bobby", row6, "R-0")
	a, b, c := h.jsonLogin("alice"), h.loginFormat(text4, "bobby"), h.jsonLogin("carol")
	for _, x := range []*client{a, b, c} {
		x.settle()
	}
	a.send(fmt.Sprintf(`{"cmd":"seek.rematch","id":1,"game":%d}`, id))
	a.expectJSON(`{"evt":"ack","id":1,"seek":1}`)
	if got := b.recv(); !strings.HasPrefix(got, "Seek new 1 alice 6 900 15 ") {
		t.Errorf("bobby got %q", got)
	}
	c.expectNothing()
	b.send("Accept 1")
	b.drainUntil("Game Start 2 ")
	if got := noTS(a.drainUntil(`{"evt":"game.start"`)); !strings.Contains(got, `"game":2,`) || !strings.Contains(got, `"color":"black"`) {
		t.Errorf("alice got %s", got)
	}
}

// Tournament rules hold across formats: a game in progress on the other
// format blocks the start, and starting removes the player's other seeks
// for everyone.
func TestCrossTournament(t *testing.T) {
	h := newHarness(t, Config{})
	for _, name := range []string{"alice", "bobby", "carol", "danny"} {
		h.addPlayer(name, false)
	}
	a, b := h.jsonLogin("alice"), h.loginFormat(text4, "bobby")
	c, d := h.jsonLogin("carol"), h.loginFormat(text4, "danny")
	for _, x := range []*client{a, b, c, d} {
		x.settle()
	}
	// alice (JSON) plays danny (text).
	a.send(`{"cmd":"seek.create","id":1,"size":5,"time":60000}`)
	a.expectJSON(`{"evt":"ack","id":1,"seek":1}`)
	d.settle()
	d.send("Accept 1")
	d.drainUntil("Game Start")
	for _, x := range []*client{a, b, c, d} {
		x.settle()
	}
	b.send(seek5Text) // bobby's seek 2
	c.settle()
	c.send(`{"cmd":"seek.create","id":2,"size":5,"time":60000,"tournament":true}`)
	c.expectJSON(`{"evt":"ack","id":2,"seek":3}`)
	for _, x := range []*client{a, b, c, d} {
		x.settle()
	}
	a.send(`{"cmd":"seek.accept","id":3,"seek":3}`)
	if got := noTS(a.recv()); !strings.HasPrefix(got, `{"evt":"error","id":3,"code":"GAMES_IN_PROGRESS"`) {
		t.Errorf("alice got %s", got)
	}

	b.send("Accept 3")
	b.drainUntil("Game Start")
	if got := noTS(a.drainUntil(`{"evt":"seek.removed","seek":2`)); got != `{"evt":"seek.removed","seek":2}` {
		t.Errorf("alice got %s", got)
	}
	d.drainUntil("Seek remove 2 bobby")
}
