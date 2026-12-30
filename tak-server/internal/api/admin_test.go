package api

import (
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/players"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

func TestAdminEndpoints(t *testing.T) {
	srv, store, reg, _, sent := newAdminServer(t)
	for _, name := range []string{"mona", "pat", "quinn", "barred"} {
		store.Create(t.Context(), name, name+"@example.com", passwordHash)
	}
	store.SetFlag(t.Context(), "mona", players.FlagMod, true)
	store.SetFlag(t.Context(), "barred", players.FlagBanned, true)
	mona, admin, pat := accessToken(t, srv, "mona", "password"), accessToken(t, srv, "admin", "password"), accessToken(t, srv, "pat", "password")
	call := func(method, path, token string, body any) (int, map[string]any) {
		return do(t, srv, method, path, body, "Authorization", "Bearer "+token)
	}
	patch := func(token, name string, body any) (int, map[string]any) {
		return call(http.MethodPatch, "/v1/admin/users/"+name, token, body)
	}
	str := func(v any) string { return fmt.Sprint(v) }

	if code, _ := call(http.MethodGet, "/v1/admin/users/pat", pat, nil); code != http.StatusForbidden {
		t.Errorf("a player reading a user: %d", code)
	}
	if code, body := call(http.MethodGet, "/v1/admin/users/PAT", mona, nil); code != http.StatusOK ||
		str(body) != "map[banned:false botLimit:1 gagged:false name:pat online:false rated:true roles:[]]" {
		t.Errorf("get: %d %v", code, body)
	}

	steps := []struct {
		token, name string
		body        any
		code        int
		want        string // the error, or changed
	}{
		{mona, "pat", map[string]any{"gagged": true, "rated": false}, http.StatusOK, "[rated gagged]"},
		{mona, "pat", map[string]any{"gagged": true, "rated": false}, http.StatusOK, "[]"},
		// Refused as a whole: a mod can't change roles, so the ungag isn't applied either.
		{mona, "pat", map[string]any{"gagged": false, "roles": map[string]bool{"bot": true}}, http.StatusForbidden, "forbidden"},
		{mona, "admin", map[string]any{"gagged": true}, http.StatusForbidden, "forbidden"},
		{mona, "mona", map[string]any{"rated": false}, http.StatusForbidden, "forbidden"},
		{mona, "pat", map[string]any{"gaged": true}, http.StatusBadRequest, "invalid_json"},
		{mona, "pat", map[string]any{"banned": true}, http.StatusBadRequest, "invalid_ban_reason"},
		{mona, "pat", map[string]any{"banned": true, "banReason": "spam\nMessage hi"}, http.StatusBadRequest, "invalid_ban_reason"},
		{admin, "pat", map[string]any{"roles": map[string]bool{"owner": true}}, http.StatusBadRequest, "invalid_role"},
		{mona, "nobody", map[string]any{"gagged": true}, http.StatusNotFound, "not_found"},
		{admin, "pat", map[string]any{"roles": map[string]bool{"bot": true}, "owner": "pat"}, http.StatusBadRequest, "invalid_owner"},
		{admin, "pat", map[string]any{"roles": map[string]bool{"bot": true}, "owner": "barred"}, http.StatusBadRequest, "invalid_owner"},
		{admin, "pat", map[string]any{"roles": map[string]bool{"bot": true}, "owner": "alice"}, http.StatusOK, "[roles owner]"},
		{admin, "pat", map[string]any{"roles": map[string]bool{"bot": false}, "rated": true}, http.StatusOK, "[roles rated]"},
	}
	for i, s := range steps {
		code, body := patch(s.token, s.name, s.body)
		got := str(body["error"])
		if code == http.StatusOK {
			got = str(body["changed"])
		}
		if code != s.code || got != s.want {
			t.Errorf("step %d %v: %d %v, want %d %s", i, s.body, code, body, s.code, s.want)
		}
	}
	if rec, _ := store.ByName(t.Context(), "pat"); !rec.IsGagged || rec.Unrated || rec.IsBot {
		t.Errorf("pat after the steps: %+v", rec)
	}

	// Granting admin comes last, so the gag in the same request still applies.
	if code, body := patch(admin, "quinn", map[string]any{"roles": map[string]bool{"admin": true}, "gagged": true}); code != http.StatusOK || str(body["changed"]) != "[roles gagged]" {
		t.Errorf("admin and gag at once: %d %v", code, body)
	}
	if rec, _ := store.ByName(t.Context(), "quinn"); !rec.IsAdmin || !rec.IsGagged {
		t.Errorf("quinn after admin and gag: %+v", rec)
	}
	if code, body := call(http.MethodGet, "/v1/admin/users?group=gag", mona, nil); code != http.StatusOK || str(body["usernames"]) != "[pat quinn]" {
		t.Errorf("list: %d %v", code, body)
	}
	if code, _ := call(http.MethodGet, "/v1/admin/users?group=everyone", mona, nil); code != http.StatusBadRequest {
		t.Errorf("bad group: %d", code)
	}

	if code, _ := call(http.MethodPost, "/v1/admin/broadcast", admin, map[string]string{"text": "a\nMessage b"}); code != http.StatusBadRequest {
		t.Errorf("a broadcast with a line break: %d, want 400", code)
	}
	if code, _ := call(http.MethodPost, "/v1/admin/broadcast", mona, map[string]string{"text": "hi"}); code != http.StatusForbidden {
		t.Errorf("a mod broadcasting: %d", code)
	}
	if code, _ := call(http.MethodPost, "/v1/admin/broadcast", admin, map[string]string{"text": "Message Restart soon"}); code != http.StatusNoContent ||
		!slices.Equal(sent.lines, []string{"Message Restart soon"}) {
		t.Errorf("broadcast: %d %v", code, sent.lines)
	}

	if code, _ := call(http.MethodPost, "/v1/admin/users/pat/kick", mona, nil); code != http.StatusNotFound {
		t.Errorf("kick while offline: %d", code)
	}
	c := attach(t, reg, store, "pat")
	if code, _ := call(http.MethodPost, "/v1/admin/users/pat/kick", mona, nil); code != http.StatusNoContent || c.closed() != transport.CloseKicked.String() {
		t.Errorf("kick: %d %s", code, c.closed())
	}
	if code, _ := call(http.MethodPost, "/v1/admin/users/pat/revoke", mona, nil); code != http.StatusForbidden {
		t.Errorf("a mod revoking: %d", code)
	}
	if code, _ := call(http.MethodPost, "/v1/admin/users/pat/revoke", admin, nil); code != http.StatusNoContent {
		t.Errorf("revoke: %d", code)
	}

	// A role and rated in one request: the online player gets both.
	attach(t, reg, store, "pat")
	for _, mod := range []bool{true, false} {
		if code, body := patch(admin, "pat", map[string]any{"roles": map[string]bool{"mod": mod}, "rated": !mod}); code != http.StatusOK {
			t.Fatalf("mod %v and rated: %d %v", mod, code, body)
		}
		if p := reg.FindOnline("pat"); p.IsMod() != mod || p.IsUnrated() != mod {
			t.Errorf("online pat: mod %v unrated %v, want both %v", p.IsMod(), p.IsUnrated(), mod)
		}
	}

	c = attach(t, reg, store, "pat")
	if code, body := patch(mona, "pat", map[string]any{"banned": true, "banReason": "spam"}); code != http.StatusOK ||
		body["banned"] != true || c.closed() != transport.CloseBanned.String() {
		t.Errorf("ban: %d %v %s", code, body, c.closed())
	}
}
