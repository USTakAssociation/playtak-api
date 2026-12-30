package session

import (
	"testing"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/players"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

func (h *harness) apiKey(bot string) string {
	h.t.Helper()
	record, _ := h.store.ByName(h.t.Context(), bot)
	key, _, err := h.m.auth.CreateKey(h.t.Context(), record.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	return key
}

func TestJSONAPIKeyLogin(t *testing.T) {
	h := newHarness(t, Config{})
	h.addPlayer("admin", false)
	h.addPlayer("mybot", false)
	h.store.SetFlag(t.Context(), "admin", players.FlagAdmin, true)
	h.store.SetFlag(t.Context(), "mybot", players.FlagBot, true)
	key := h.apiKey("mybot")

	c := h.connectJSON()
	c.send(`{"cmd":"session.login","id":1,"api_key":"ptk_wrong"}`)
	c.expectJSON(`{"evt":"error","id":1,"code":"AUTH_FAILED","message":"Unknown or revoked API key"}`)
	c.send(`{"cmd":"session.login","id":2,"api_key":"` + key + `"}`)
	c.expectJSON(`{"evt":"ack","id":2}`)
	c.expectJSON(`{"evt":"session.welcome","username":"mybot","roles":["bot"],"games":[],"private_rooms":[]}`)
	c.drainUntil(`{"evt":"session.online"`)
	withToken := h.jsonLogin("mybot")

	// Removing the bot role revokes the key and closes only the key login.
	ad := h.jsonLogin("admin")
	c.settle()
	withToken.settle()
	ad.send(`{"cmd":"admin.set_role","id":3,"username":"mybot","role":"bot","enabled":false}`)
	ad.expectJSON(`{"evt":"ack","id":3,"changed":true}`)
	c.expectFarewell(transport.CloseAPIKeyRevoked, `{"evt":"session.closed","reason":"api_key_revoked","message":"The bot role was removed, so its API key was revoked"}`)
	withToken.settle()
	if p := h.m.players.FindOnline("mybot"); p == nil || len(p.Clients()) != 1 {
		t.Error("the access-token login should still be open")
	}

	// The key no longer works, even once the role is back.
	h.store.SetFlag(t.Context(), "mybot", players.FlagBot, true)
	d := h.connectJSON()
	d.send(`{"cmd":"session.login","id":4,"api_key":"` + key + `"}`)
	d.expectJSON(`{"evt":"error","id":4,"code":"AUTH_FAILED","message":"Unknown or revoked API key"}`)
}
