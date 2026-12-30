package jsonsuite_test

import (
	"net/http"
	"slices"
	"testing"

	"tak-tests/internal/client"
)

// The REST admin endpoints that replace admin.* (json-protocol.md, Admin).

func rest(t *testing.T, method, path string, body any) (int, client.Msg) {
	t.Helper()
	return client.REST(t, httpAddr(), method, path, adminToken(t), body)
}

func TestRESTAdminRefusesNonAdmins(t *testing.T) {
	name, password := testUser(t, 1)
	token := client.AccessToken(t, httpAddr(), name, password)
	if code, _ := client.REST(t, httpAddr(), "GET", "/v1/admin/users?group=online", token, nil); code != http.StatusForbidden {
		t.Errorf("list as a player: %d, want 403", code)
	}
	if code, _ := client.REST(t, httpAddr(), "GET", "/v1/admin/users?group=online", "", nil); code != http.StatusUnauthorized {
		t.Errorf("list without a token: %d, want 401", code)
	}
}

func TestRESTAdminListUsers(t *testing.T) {
	name, _ := adminUser(t)
	code, m := rest(t, "GET", "/v1/admin/users?group=admin", nil)
	if code != http.StatusOK || !slices.Contains(usernames(m), name) {
		t.Errorf("admin list: %d %v", code, m)
	}
	if code, m := rest(t, "GET", "/v1/admin/users?group=nonsense", nil); code != http.StatusBadRequest || m.Str("error") != "invalid_group" {
		t.Errorf("bad group: %d %v", code, m)
	}
}

func TestRESTAdminGetUser(t *testing.T) {
	name, _ := testUser(t, 1)
	code, m := rest(t, "GET", "/v1/admin/users/"+name, nil)
	if code != http.StatusOK || m.Str("name") != name || !m.Bool("rated") {
		t.Errorf("get user: %d %v", code, m)
	}
	if code, _ := rest(t, "GET", "/v1/admin/users/nosuchplayer12345", nil); code != http.StatusNotFound {
		t.Errorf("get missing user: %d, want 404", code)
	}
}

func TestRESTAdminPatchGag(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		target := user(t, tr, 2)
		path := "/v1/admin/users/" + target.Name
		code, m := rest(t, "PATCH", path, fields{"gagged": true})
		t.Cleanup(func() { rest(t, "PATCH", path, fields{"gagged": false}) })
		if code != http.StatusOK || !m.Bool("gagged") {
			t.Fatalf("gag: %d %v", code, m)
		}
		if changed, _ := m["changed"].([]any); len(changed) != 1 || changed[0] != "gagged" {
			t.Errorf("changed %v, want [gagged]", m["changed"])
		}
		target.Fail("chat.send", fields{"room": "global", "text": "gagged"}, "PERMISSION_DENIED")
		rest(t, "PATCH", path, fields{"gagged": false})
		target.Do("chat.send", fields{"room": "global", "text": "free"})
	})
}

func TestRESTAdminPatchRated(t *testing.T) {
	name, _ := testUser(t, 3)
	path := "/v1/admin/users/" + name
	t.Cleanup(func() { rest(t, "PATCH", path, fields{"rated": true}) })
	if code, m := rest(t, "PATCH", path, fields{"rated": false}); code != http.StatusOK || m.Bool("rated") {
		t.Errorf("unrate: %d %v", code, m)
	}
	if code, m := rest(t, "PATCH", path, fields{"nonsense": 1}); code != http.StatusBadRequest || m.Str("error") != "invalid_json" {
		t.Errorf("unknown field: %d %v", code, m)
	}
}

func TestRESTAdminKick(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		target := guest(t, tr)
		if code, _ := rest(t, "POST", "/v1/admin/users/"+target.Name+"/kick", nil); !status(code) {
			t.Fatalf("kick: %d", code)
		}
		if m := target.Closed(); m.Str("reason") != "kicked" {
			t.Errorf("session.closed %s", m.Raw())
		}
	})
}

func TestRESTAdminRevoke(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		target := user(t, tr, 2)
		if code, _ := rest(t, "POST", "/v1/admin/users/"+target.Name+"/revoke", nil); !status(code) {
			t.Fatalf("revoke: %d", code)
		}
		if m := target.Closed(); m.Str("reason") != "revoked" {
			t.Errorf("session.closed %s", m.Raw())
		}
	})
}

func TestRESTAdminBroadcast(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		listener := guest(t, tr)
		text := unique("REST notice ")
		if code, _ := rest(t, "POST", "/v1/admin/broadcast", fields{"text": text}); !status(code) {
			t.Fatalf("broadcast: %d", code)
		}
		listener.NextWhere("session.notice", func(m client.Msg) bool { return m.Str("text") == text })
		if code, m := rest(t, "POST", "/v1/admin/broadcast", fields{"text": ""}); code != http.StatusBadRequest || m.Str("error") != "invalid_text" {
			t.Errorf("empty broadcast: %d %v", code, m)
		}
	})
}
