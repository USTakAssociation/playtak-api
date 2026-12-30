package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/players"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

// keyClient is a connection that logged in with an API key, or not.
type keyClient struct {
	closedClient
	key bool
}

func (c *keyClient) APIKeyLogin() bool { return c.key }

func TestBotAPIKeys(t *testing.T) {
	srv, store, reg, _ := newAccountServer(t)
	for _, name := range []string{"mybot", "bob", "mona", "otherbot"} {
		store.Create(t.Context(), name, name+"@example.com", passwordHash)
	}
	store.SetFlag(t.Context(), "mybot", players.FlagBot, true)
	store.SetFlag(t.Context(), "otherbot", players.FlagBot, true)
	store.SetFlag(t.Context(), "mona", players.FlagMod, true)
	alice, bob, mona := accessToken(t, srv, "alice", "password"), accessToken(t, srv, "bob", "password"), accessToken(t, srv, "mona", "password")
	call := func(method, path, token string, body any) (int, map[string]any) {
		return do(t, srv, method, path, body, "Authorization", "Bearer "+token)
	}
	owner := func(token, bot, name string) (int, map[string]any) {
		return call(http.MethodPatch, "/v1/admin/users/"+bot, token, map[string]string{"owner": name})
	}

	for _, tc := range []struct {
		token, bot, owner string
		code              int
	}{
		{alice, "mybot", "alice", http.StatusForbidden},
		{mona, "nobot", "alice", http.StatusNotFound},
		{mona, "alice", "bob", http.StatusBadRequest}, // not a bot
		{mona, "mybot", "nobody", http.StatusBadRequest},
		{mona, "mybot", "otherbot", http.StatusBadRequest}, // a bot can't own a bot
		{mona, "mybot", "alice", http.StatusOK},
	} {
		if code, body := owner(tc.token, tc.bot, tc.owner); code != tc.code {
			t.Errorf("owner of %s = %s: %d %v, want %d", tc.bot, tc.owner, code, body, tc.code)
		}
	}
	if code, body := call(http.MethodGet, "/v1/bots", alice, nil); code != http.StatusOK || len(body["bots"].([]any)) != 1 {
		t.Errorf("alice's bots: %d %v", code, body)
	}
	if _, body := call(http.MethodGet, "/v1/bots", bob, nil); len(body["bots"].([]any)) != 0 {
		t.Errorf("bob's bots should be [], got %v", body)
	}

	path := "/v1/bots/mybot/api-key"
	if code, _ := call(http.MethodPost, path, bob, nil); code != http.StatusForbidden {
		t.Errorf("not the owner: %d", code)
	}
	if code, _ := call(http.MethodGet, path, alice, nil); code != http.StatusNotFound {
		t.Errorf("no key yet: %d", code)
	}
	code, body := call(http.MethodPost, path, alice, nil)
	if code != http.StatusCreated || !strings.HasPrefix(body["apiKey"].(string), "ptk_") || body["prefix"] == nil || body["createdAt"] == nil {
		t.Fatalf("create: %d %v", code, body)
	}
	if code, body := call(http.MethodGet, path, alice, nil); code != http.StatusOK || body["lastUsedAt"] != nil {
		t.Errorf("get: %d %v", code, body)
	}
	if _, body := call(http.MethodGet, "/v1/bots", alice, nil); body["bots"].([]any)[0].(map[string]any)["hasApiKey"] != true {
		t.Errorf("hasApiKey: %v", body)
	}

	// Replacing the key closes the connections that used it, and no other.
	record, _ := store.ByName(t.Context(), "mybot")
	p := reg.Acquire(record)
	byKey, byToken := &keyClient{key: true}, &keyClient{}
	reg.Attach(p, byKey)
	reg.Attach(p, byToken)
	if code, _ := call(http.MethodPost, path, mona, nil); code != http.StatusCreated {
		t.Errorf("a mod replaces the key: %d", code)
	}
	if byKey.closed() != transport.CloseAPIKeyReplaced.String() || byToken.closed() != "open" {
		t.Errorf("after replace: key login %s, token login %s", byKey.closed(), byToken.closed())
	}
	byKey2 := &keyClient{key: true}
	reg.Attach(p, byKey2)
	if code, _ := call(http.MethodDelete, path, alice, nil); code != http.StatusNoContent {
		t.Errorf("delete: %d", code)
	}
	if byKey2.closed() != transport.CloseAPIKeyRevoked.String() || byToken.closed() != "open" {
		t.Errorf("after delete: key login %s, token login %s", byKey2.closed(), byToken.closed())
	}
	if code, _ := call(http.MethodDelete, path, alice, nil); code != http.StatusNotFound {
		t.Errorf("delete again: %d", code)
	}
	if code, _ := call(http.MethodGet, "/v1/bots", "nope", nil); code != http.StatusUnauthorized {
		t.Errorf("no login: %d", code)
	}
}

func TestCreateBots(t *testing.T) {
	srv, store, _, _ := newAccountServer(t)
	for _, name := range []string{"mona", "botty"} {
		store.Create(t.Context(), name, name+"@example.com", passwordHash)
	}
	store.SetFlag(t.Context(), "mona", players.FlagMod, true)
	alice, mona, botty := accessToken(t, srv, "alice", "password"), accessToken(t, srv, "mona", "password"), accessToken(t, srv, "botty", "password")
	store.SetFlag(t.Context(), "botty", players.FlagBot, true)
	create := func(token, name string) (int, map[string]any) {
		return do(t, srv, http.MethodPost, "/v1/bots", map[string]string{"name": name}, "Authorization", "Bearer "+token)
	}
	limit := func(token, name string, body any) int {
		code, _ := do(t, srv, http.MethodPatch, "/v1/admin/users/"+name, body, "Authorization", "Bearer "+token)
		return code
	}

	if _, body := do(t, srv, http.MethodGet, "/v1/bots", nil, "Authorization", "Bearer "+alice); body["limit"] != 1.0 {
		t.Errorf("default limit: %v", body)
	}
	code, body := create(alice, "AliceBot")
	if code != http.StatusCreated || body["name"] != "AliceBot" || !strings.HasPrefix(body["apiKey"].(string), "ptk_") {
		t.Fatalf("create: %d %v", code, body)
	}
	if bot, _ := store.ByName(t.Context(), "AliceBot"); !bot.IsBot || !bot.Unrated || bot.Email != "alice@example.com" {
		t.Errorf("the bot: %+v", bot)
	}
	for _, tc := range []struct {
		token, name string
		code        int
		err         string
	}{
		{alice, "AliceBot2", http.StatusConflict, "bot_limit"},
		{alice, "alicebot", http.StatusConflict, "name_taken"},
		{alice, "MyGuestBot", http.StatusBadRequest, "guest_name"},
		{alice, "x", http.StatusBadRequest, "invalid_username"},
		{botty, "BottyJr", http.StatusForbidden, "forbidden"},
	} {
		if code, body := create(tc.token, tc.name); code != tc.code || body["error"] != tc.err {
			t.Errorf("create %s: %d %v, want %d %s", tc.name, code, body, tc.code, tc.err)
		}
	}
	if _, err := store.ByName(t.Context(), "AliceBot2"); err == nil {
		t.Error("a bot over the limit must not be created")
	}

	for _, tc := range []struct {
		token, name string
		body        any
		code        int
	}{
		{alice, "alice", map[string]int{"botLimit": 5}, http.StatusForbidden},
		{mona, "alice", map[string]int{"botLimit": 21}, http.StatusBadRequest},
		{mona, "alice", map[string]string{"botLimit": "3"}, http.StatusBadRequest},
		{mona, "nobody", map[string]int{"botLimit": 3}, http.StatusNotFound},
		{mona, "botty", map[string]int{"botLimit": 3}, http.StatusBadRequest}, // bots can't own bots
		{mona, "alice", map[string]int{"botLimit": 3}, http.StatusOK},
	} {
		if code := limit(tc.token, tc.name, tc.body); code != tc.code {
			t.Errorf("limit %s %v: %d, want %d", tc.name, tc.body, code, tc.code)
		}
	}
	if code, body := create(alice, "AliceBot2"); code != http.StatusCreated {
		t.Errorf("after the limit is raised: %d %v", code, body)
	}

	// With one bot left under the limit, concurrent creations make one bot.
	codes := make(chan int, 5)
	for i := range 5 {
		go func() {
			code, _ := create(alice, "RaceBot"+string(rune('a'+i)))
			codes <- code
		}()
	}
	created := 0
	for range 5 {
		if <-codes == http.StatusCreated {
			created++
		}
	}
	if _, body := do(t, srv, http.MethodGet, "/v1/bots", nil, "Authorization", "Bearer "+alice); created != 1 || len(body["bots"].([]any)) != 3 {
		t.Errorf("concurrent creations made %d bots, alice owns %v", created, body["bots"])
	}
}
