package session

import (
	"testing"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/players"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

// expectFarewell waits for the connection to close for reason, and checks
// the session.closed a JSON client gets.
func (c *client) expectFarewell(reason transport.CloseReason, want string) {
	c.t.Helper()
	c.expectClosed(reason)
	if got := noTS(c.conn.peer.Farewell(reason)); got != want {
		c.t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestJSONModeration(t *testing.T) {
	h := newHarness(t, Config{})
	for _, name := range []string{"admin", "mona", "alice", "bobby", "carol", "dave"} {
		h.addPlayer(name, name == "mona")
	}
	h.store.SetFlag(t.Context(), "admin", players.FlagAdmin, true)
	ad, mo, a, b, c := h.jsonLogin("admin"), h.jsonLogin("mona"), h.jsonLogin("alice"), h.jsonLogin("bobby"), h.jsonLogin("carol")
	text := loginAs(h, "dave")
	for _, x := range []*client{ad, mo, a, b, c, text} {
		x.settle()
	}

	steps := []struct {
		who       *client
		cmd, want string
	}{
		{a, `{"cmd":"admin.gag","id":1,"username":"bobby"}`, `{"evt":"error","id":1,"code":"PERMISSION_DENIED","message":"You may not do this"}`},
		{mo, `{"cmd":"admin.gag","id":2,"username":"bobby"}`, `{"evt":"ack","id":2}`},
		{mo, `{"cmd":"admin.gag","id":3,"username":"bobby"}`, `{"evt":"ack","id":3}`}, // already gagged
		{mo, `{"cmd":"admin.gag","id":4,"username":"nobody"}`, `{"evt":"error","id":4,"code":"NOT_FOUND","message":"No such player"}`},
		{mo, `{"cmd":"admin.gag","id":5,"username":"admin"}`, `{"evt":"error","id":5,"code":"PERMISSION_DENIED","message":"You don't have rights"}`},
		{mo, `{"cmd":"admin.list","id":6,"group":"gag"}`, `{"evt":"ack","id":6,"usernames":["bobby"]}`},
		{mo, `{"cmd":"admin.list","id":7,"group":"ban"}`, `{"evt":"ack","id":7,"usernames":[]}`},
		{mo, `{"cmd":"admin.list","id":8,"group":"everyone"}`, `{"evt":"error","id":8,"code":"INVALID_FIELD","message":"Missing or wrong field: group","field":"group"}`},
		{mo, `{"cmd":"admin.ban","id":9,"username":"carol"}`, `{"evt":"error","id":9,"code":"INVALID_FIELD","message":"Missing or wrong field: reason","field":"reason"}`},
		{mo, `{"cmd":"admin.set_role","id":10,"username":"alice","role":"bot","enabled":true}`, `{"evt":"error","id":10,"code":"PERMISSION_DENIED","message":"Permission denied"}`},
		{ad, `{"cmd":"admin.set_role","id":11,"username":"alice","role":"bot","enabled":true}`, `{"evt":"ack","id":11,"changed":true}`},
		{ad, `{"cmd":"admin.set_role","id":12,"username":"alice","role":"bot","enabled":true}`, `{"evt":"ack","id":12,"changed":false}`},
		{ad, `{"cmd":"admin.set_role","id":13,"username":"alice","role":"bot"}`, `{"evt":"error","id":13,"code":"INVALID_FIELD","message":"Missing or wrong field: enabled","field":"enabled"}`},
	}
	for _, s := range steps {
		s.who.send(s.cmd)
		s.who.expectJSON(s.want)
	}

	// A broadcast is a line as given for text, session.notice without the
	// leading "Message " for JSON.
	ad.send(`{"cmd":"admin.broadcast","id":14,"text":"Message Server restarting soon"}`)
	ad.expectJSON(`{"evt":"ack","id":14}`)
	ad.expectJSON(`{"evt":"session.notice","text":"Server restarting soon"}`)
	a.expectJSON(`{"evt":"session.notice","text":"Server restarting soon"}`)
	text.expect("Message Server restarting soon")
	for _, x := range []*client{mo, b, c} {
		x.settle()
	}

	mo.send(`{"cmd":"admin.kick","id":15,"username":"alice"}`)
	mo.expectJSON(`{"evt":"ack","id":15}`)
	a.expectFarewell(transport.CloseKicked, `{"evt":"session.closed","reason":"kicked","message":"A moderator kicked you"}`)

	mo.settle()
	mo.send(`{"cmd":"admin.ban","id":16,"username":"bobby","reason":"Spamming chat"}`)
	mo.expectJSON(`{"evt":"ack","id":16}`)
	b.expectFarewell(transport.CloseBanned, `{"evt":"session.closed","reason":"banned","message":"You have been banned. Reason: Spamming chat"}`)

	ad.settle()
	ad.send(`{"cmd":"admin.revoke","id":17,"username":"carol"}`)
	ad.expectJSON(`{"evt":"ack","id":17}`)
	c.expectFarewell(transport.CloseRevoked, `{"evt":"session.closed","reason":"revoked","message":"An admin revoked your tokens. Log in again"}`)
}
