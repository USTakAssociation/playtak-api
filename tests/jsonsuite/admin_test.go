package jsonsuite_test

import (
	"net/http"
	"slices"
	"testing"

	"tak-tests/internal/client"
)

// These are the text suite's sudo tests over admin.*. rest_admin_test.go
// covers the REST endpoints that replace them.

func usernames(m client.Msg) []string {
	var out []string
	for _, u := range m["usernames"].([]any) {
		out = append(out, u.(string))
	}
	return out
}

func list(t *testing.T, c *client.JSONClient, group string) []string {
	t.Helper()
	return usernames(c.Do("admin.list", fields{"group": group}))
}

func TestSudoRejectedForGuest(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		guest(t, tr).Fail("admin.list", fields{"group": "online"}, "PERMISSION_DENIED")
	})
}

func TestSudoRejectedForNormalUser(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		user(t, tr, 1).Fail("admin.list", fields{"group": "online"}, "PERMISSION_DENIED")
	})
}

func TestSudoListOnline(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, g := admin(t, tr), guest(t, tr)
		if got := list(t, a, "online"); !slices.Contains(got, a.Name) || !slices.Contains(got, g.Name) {
			t.Errorf("online %v lacks %s or %s", got, a.Name, g.Name)
		}
	})
}

func TestSudoListMod(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) { list(t, admin(t, tr), "mod") })
}

func TestSudoListBan(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) { list(t, admin(t, tr), "ban") })
}

func TestSudoListGag(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) { list(t, admin(t, tr), "gag") })
}

func TestSudoListAdmin(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a := admin(t, tr)
		if got := list(t, a, "admin"); !slices.Contains(got, a.Name) {
			t.Errorf("admin %v lacks %s", got, a.Name)
		}
	})
}

func TestSudoListUnknownGroup(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		admin(t, tr).Fail("admin.list", fields{"group": "nonsense"}, "INVALID_FIELD")
	})
}

func TestSudoGagAndUngag(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, target := admin(t, tr), user(t, tr, 2)
		a.Do("admin.gag", fields{"username": target.Name})
		t.Cleanup(func() { a.Reply(a.Send("admin.ungag", fields{"username": target.Name})) })
		if !slices.Contains(list(t, a, "gag"), target.Name) {
			t.Errorf("gag list lacks %s", target.Name)
		}
		target.Fail("chat.send", fields{"room": "global", "text": "gagged"}, "PERMISSION_DENIED")
		a.Do("admin.ungag", fields{"username": target.Name})
		target.Do("chat.send", fields{"room": "global", "text": "free"})
	})
}

func TestSudoGagNonExistentUser(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		admin(t, tr).Fail("admin.gag", fields{"username": "nosuchplayer12345"}, "NOT_FOUND")
	})
}

// Ungagging a player who isn't gagged is acknowledged and changes nothing.
func TestSudoUngagNotGaggedUser(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a := admin(t, tr)
		name, _ := testUser(t, 1)
		a.Do("admin.ungag", fields{"username": name})
		if slices.Contains(list(t, a, "gag"), name) {
			t.Errorf("gag list has %s", name)
		}
	})
}

func TestSudoKick(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, target := admin(t, tr), user(t, tr, 2)
		a.Do("admin.kick", fields{"username": target.Name})
		if m := target.Closed(); m.Str("reason") != "kicked" {
			t.Errorf("session.closed %s", m.Raw())
		}
	})
}

func TestSudoKickNotLoggedIn(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		name, _ := testUser(t, 1)
		admin(t, tr).Fail("admin.kick", fields{"username": name}, "NOT_FOUND")
	})
}

func TestSudoBroadcast(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, listener := admin(t, tr), guest(t, tr)
		text := unique("Server going down ")
		a.Do("admin.broadcast", fields{"text": text})
		listener.NextWhere("session.notice", func(m client.Msg) bool { return m.Str("text") == text })
	})
}

// Broadcast is admin-only. A moderator is made for the test and removed after.
func TestSudoBroadcastRejectedForMod(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a := admin(t, tr)
		name, _ := testUser(t, 3)
		a.Do("admin.set_role", fields{"username": name, "role": "mod", "enabled": true})
		t.Cleanup(func() { a.Reply(a.Send("admin.set_role", fields{"username": name, "role": "mod", "enabled": false})) })
		user(t, tr, 3).Fail("admin.broadcast", fields{"text": "hi"}, "PERMISSION_DENIED")
	})
}

// JSON never carries passwords: the admin sets one over REST.
func TestSudoSetPassword(t *testing.T) {
	name, password := testUser(t, 1)
	code, m := client.REST(t, httpAddr(), "POST", "/v1/admin/users/"+name+"/password", adminToken(t), fields{"password": password})
	if !status(code) {
		t.Fatalf("set password: %d %v", code, m)
	}
	client.AccessToken(t, httpAddr(), name, password)
	if code, _ := client.REST(t, httpAddr(), "POST", "/v1/admin/users/"+name+"/password", "", fields{"password": password}); code != http.StatusUnauthorized {
		t.Errorf("set password without a token: %d, want 401", code)
	}
}
