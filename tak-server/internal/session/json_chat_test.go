package session

import (
	"strings"
	"testing"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/players"
)

// JSON and text players share rooms and the global room, each in their
// own format; only JSON hears who joins and leaves.
func TestJSONChat(t *testing.T) {
	h := newHarness(t, Config{})
	for _, name := range []string{"alice", "bob", "carol", "gaggy"} {
		h.addPlayer(name, false)
	}
	h.store.SetFlag(t.Context(), "gaggy", players.FlagGagged, true)
	a, b, g := h.jsonLogin("alice"), h.jsonLogin("bob"), h.jsonLogin("gaggy")
	c := loginAs(h, "carol")
	for _, x := range []*client{a, b, c, g} {
		x.settle()
	}

	c.send("JoinRoom lobby")
	c.expect("Joined room lobby")
	a.send(`{"cmd":"chat.join","id":1,"room":"lobby"}`)
	a.expectJSON(`{"evt":"ack","id":1}`)
	a.expectJSON(`{"evt":"chat.joined","room":"lobby","username":"alice"}`)
	c.expectNothing() // text has no line for someone else joining

	a.send(`{"cmd":"chat.send","id":2,"room":"lobby","text":"hi"}`)
	a.expectJSON(`{"evt":"ack","id":2}`)
	a.expectJSON(`{"evt":"chat.message","room":"lobby","username":"alice","text":"hi"}`)
	c.expect("ShoutRoom lobby <alice> hi")

	b.send(`{"cmd":"chat.send","id":3,"room":"global","text":"hey"}`)
	b.expectJSON(`{"evt":"ack","id":3}`)
	b.expectJSON(`{"evt":"chat.message","room":"global","username":"bob","text":"hey"}`)
	a.expectJSON(`{"evt":"chat.message","room":"global","username":"bob","text":"hey"}`)
	c.expect("Shout <bob> hey")
	c.send("Shout yo")
	c.expect("Shout <carol> yo")
	b.expectJSON(`{"evt":"chat.message","room":"global","username":"carol","text":"yo"}`)
	a.expectJSON(`{"evt":"chat.message","room":"global","username":"carol","text":"yo"}`)
	g.settle()

	refusals := []struct{ cmd, want string }{
		{`{"cmd":"chat.join","id":4,"room":"two words"}`, `{"evt":"error","id":4,"code":"INVALID_FIELD","message":"Missing or wrong field: room","field":"room"}`},
		{`{"cmd":"chat.join","id":5,"room":"` + strings.Repeat("x", 65) + `"}`, `{"evt":"error","id":5,"code":"INVALID_FIELD","message":"Missing or wrong field: room","field":"room"}`},
		{`{"cmd":"chat.join","id":6,"room":"global"}`, `{"evt":"error","id":6,"code":"PERMISSION_DENIED","message":"That room name is reserved"}`},
		{`{"cmd":"chat.join","id":7,"room":"private:1"}`, `{"evt":"error","id":7,"code":"PERMISSION_DENIED","message":"That room name is reserved"}`},
		{`{"cmd":"chat.send","id":8,"room":"lobby","text":"hi"}`, `{"evt":"error","id":8,"code":"NOT_IN_ROOM","message":"You are not in that room"}`},
		{`{"cmd":"chat.send","id":9,"room":"global","text":"` + strings.Repeat("x", 257) + `"}`, `{"evt":"error","id":9,"code":"INVALID_FIELD","message":"Missing or wrong field: text","field":"text"}`},
		{`{"cmd":"chat.leave","id":10,"room":"global"}`, `{"evt":"error","id":10,"code":"NOT_IN_ROOM","message":"You are not in that room"}`},
	}
	for _, r := range refusals {
		b.send(r.cmd)
		b.expectJSON(r.want)
	}
	g.send(`{"cmd":"chat.send","id":11,"room":"global","text":"spam"}`)
	g.expectJSON(`{"evt":"error","id":11,"code":"PERMISSION_DENIED","message":"You are gagged"}`)
	a.expectNothing()
	c.expectNothing()

	a.send(`{"cmd":"chat.leave","id":12,"room":"lobby"}`)
	a.expectJSON(`{"evt":"ack","id":12}`)
	a.expectJSON(`{"evt":"chat.left","room":"lobby","username":"alice"}`)
	a.send(`{"cmd":"chat.leave","id":13,"room":"lobby"}`)
	a.expectJSON(`{"evt":"error","id":13,"code":"NOT_IN_ROOM","message":"You are not in that room"}`)
	c.send("LeaveRoom lobby")
	c.expect("OK")
	c.send("LeaveRoom lobby") // text has always got OK
	c.expect("OK")
}

// A game's room is for its observers while it is in progress; its players
// join it after the game. Only games that exist have a room.
func TestGameRoom(t *testing.T) {
	h := newHarness(t, Config{})
	for _, name := range []string{"alice", "bob", "carol", "dave"} {
		h.addPlayer(name, false)
	}
	a, b, d := h.jsonLogin("alice"), h.jsonLogin("bob"), h.jsonLogin("dave")
	c := loginAs(h, "carol")
	for _, x := range []*client{a, b, c, d} {
		x.settle()
	}
	a.send(`{"cmd":"seek.create","id":1,"size":5,"time":60000,"color":"white"}`)
	a.expectJSON(`{"evt":"ack","id":1,"seek":1}`)
	b.drainUntil(`{"evt":"seek.added"`)
	b.send(`{"cmd":"seek.accept","id":2,"seek":1}`)
	b.expectJSON(`{"evt":"ack","id":2,"game":1}`)
	for _, x := range []*client{a, b, c, d} {
		x.settle()
	}

	a.send(`{"cmd":"chat.join","id":3,"room":"game:1"}`)
	a.expectJSON(`{"evt":"error","id":3,"code":"PERMISSION_DENIED","message":"You play in this game: chat with your opponent in your private room"}`)
	for i, room := range []string{"game:99", "game:01", "game:x"} {
		d.send(`{"cmd":"chat.join","id":` + string(rune('4'+i)) + `,"room":"` + room + `"}`)
		d.expectJSON(`{"evt":"error","id":` + string(rune('4'+i)) + `,"code":"NOT_FOUND","message":"No such game"}`)
	}
	c.send("JoinRoom game:99") // refused: text has no error for it
	c.expectNothing()
	c.send("JoinRoom game:1")
	c.expect("Joined room game:1")
	d.send(`{"cmd":"chat.join","id":7,"room":"game:1"}`)
	d.expectJSON(`{"evt":"ack","id":7}`)
	d.expectJSON(`{"evt":"chat.joined","room":"game:1","username":"dave"}`)

	b.send(`{"cmd":"game.resign","id":8,"game":1}`)
	b.expectJSON(`{"evt":"ack","id":8}`)
	a.drainUntil(`{"evt":"game.over"`)
	a.settle()
	d.settle()
	a.send(`{"cmd":"chat.join","id":9,"room":"game:1"}`)
	a.expectJSON(`{"evt":"ack","id":9}`)
	a.expectJSON(`{"evt":"chat.joined","room":"game:1","username":"alice"}`)
	d.expectJSON(`{"evt":"chat.joined","room":"game:1","username":"alice"}`)

	// Closing a connection leaves its rooms.
	d.conn.peer.Closed()
	a.drainUntil(`{"evt":"chat.left","room":"game:1","username":"dave"`)
}
