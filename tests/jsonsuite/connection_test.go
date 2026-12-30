package jsonsuite_test

import (
	"strings"
	"testing"
	"time"

	"tak-tests/internal/client"
)

// A JSON connection has no greeting: session.init's ack names the server
// and the version it chose.
func TestConnectionWelcomeMessage(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		c := client.NewJSON(t, tr, telnetAddr(), wsAddr())
		ack := c.Init()
		if ack.Str("version") != "1.0" || !strings.HasPrefix(ack.Str("server"), "tak-server") {
			t.Errorf("init ack %s", ack.Raw())
		}
	})
}

// After login: the ack, then session.welcome, then the lists.
func TestConnectionWelcomeMessageOrdering(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		c := connect(t, tr)
		id := c.Send("session.login", fields{"guest_token": guestToken(t)})
		var got []string
		for _, want := range []string{"ack", "session.welcome", "seek.list", "game.list", "session.online"} {
			m := c.Recv()
			got = append(got, m.Evt())
			if m.Evt() != want {
				t.Fatalf("events %v, want %s next", got, want)
			}
			if want == "ack" && m.Int("id") != id {
				t.Errorf("ack for %d, want %d", m.Int("id"), id)
			}
		}
	})
}

// A client that closes before logging in leaves nothing behind.
func TestConnectionQuitBeforeLogin(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		c := connect(t, tr)
		c.Close()
		guest(t, tr) // the server still takes connections
	})
}

// Closing after login takes the player off the online list.
func TestConnectionQuitAfterLogin(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		watcher, c := guest(t, tr), guest(t, tr)
		watcher.NextWhere("session.online", func(m client.Msg) bool { return hasName(m, c.Name) })
		c.Close()
		watcher.NextWhere("session.online", func(m client.Msg) bool { return !hasName(m, c.Name) })
	})
}

func hasName(m client.Msg, name string) bool {
	names, _ := m["usernames"].([]any)
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}

// Before session.init, every command but ping needs it; an unknown command
// after it is UNKNOWN_COMMAND.
func TestConnectionUnknownCommandPreAuth(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		c := client.NewJSON(t, tr, telnetAddr(), wsAddr())
		c.Fail("seek.list", nil, "INIT_REQUIRED")
		c.Init()
		c.Fail("no.such", nil, "UNKNOWN_COMMAND")
		c.Fail("seek.list", nil, "NOT_AUTHENTICATED")
	})
}

func TestConnectionUnknownCommandPostAuth(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		c := guest(t, tr)
		c.Fail("no.such", nil, "UNKNOWN_COMMAND")
		c.SendRaw("not json")
		if m := c.Recv(); m.Str("code") != "INVALID_JSON" || m["id"] != nil {
			t.Errorf("got %s, want INVALID_JSON with no id", m.Raw())
		}
		c.Do("session.ping", nil) // still connected
	})
}

// client_name is part of session.init; a missing one is refused.
func TestConnectionClientNameOK(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		c := client.NewJSON(t, tr, telnetAddr(), wsAddr())
		m := c.Fail("session.init", fields{"version": "1.0", "client_version": "1"}, "INVALID_FIELD")
		if m.Str("field") != "client_name" {
			t.Errorf("got %s", m.Raw())
		}
		c.Init()
	})
}

// session.init comes once, before login.
func TestConnectionClientNameBeforeLogin(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		c := guest(t, tr)
		c.Fail("session.init", fields{"version": "1.0", "client_name": "x", "client_version": "1"}, "ALREADY_INITIALIZED")
	})
}

func TestConnectionPingPreAuth(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		c := client.NewJSON(t, tr, telnetAddr(), wsAddr())
		c.Do("session.ping", nil) // even before session.init
		c.Init()
		c.Do("session.ping", nil)
	})
}

func TestConnectionPingPostAuth(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		guest(t, tr).Do("session.ping", nil)
	})
}

func TestConnectionMultiplePings(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		c := guest(t, tr)
		ids := []int{c.Send("session.ping", nil), c.Send("session.ping", nil), c.Send("session.ping", nil)}
		for _, id := range ids {
			if m := c.Recv(); m.Evt() != "ack" || m.Int("id") != id {
				t.Errorf("got %s, want the ack for %d in order", m.Raw(), id)
			}
		}
	})
}

// Another login updates everyone's session.online.
func TestConnectionOnlineCountOnConnect(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		c := guest(t, tr)
		other := guest(t, tr)
		m := c.NextWhere("session.online", func(m client.Msg) bool { return hasName(m, other.Name) })
		if names, _ := m["usernames"].([]any); m.Int("count") != len(names) {
			t.Errorf("count %d with %d names", m.Int("count"), len(names))
		}
	})
}

// The login's own session.online lists the player.
func TestConnectionOnlinePlayers(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		c := connect(t, tr)
		c.Do("session.login", fields{"guest_token": guestToken(t)})
		name := c.Next("session.welcome").Str("username")
		if m := c.Next("session.online"); !hasName(m, name) {
			t.Errorf("session.online %s doesn't list %s", m.Raw(), name)
		}
		c.Quiet(200*time.Millisecond, "error")
	})
}
