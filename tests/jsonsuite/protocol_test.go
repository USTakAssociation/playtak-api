package jsonsuite_test

import (
	"testing"

	"tak-tests/internal/client"
)

// The text Protocol tests check each version's line formats. JSON has one
// format per major version, chosen by session.init; these test that.

func TestProtocolInitVersion(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		c := client.NewJSON(t, tr, telnetAddr(), wsAddr())
		m := c.Do("session.init", fields{"version": "1.0", "client_name": "tak-tests", "client_version": "1"})
		if m.Str("version") != "1.0" || m.Str("server") == "" {
			t.Errorf("init ack %s", m.Raw())
		}
	})
}

// A newer minor version gets the server's highest 1.x.
func TestProtocolInitNewerMinor(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		c := client.NewJSON(t, tr, telnetAddr(), wsAddr())
		if m := c.Do("session.init", fields{"version": "1.99", "client_name": "tak-tests", "client_version": "1"}); m.Str("version") != "1.0" {
			t.Errorf("init ack %s, want version 1.0", m.Raw())
		}
	})
}

func TestProtocolInitUnsupportedMajor(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		c := client.NewJSON(t, tr, telnetAddr(), wsAddr())
		c.Fail("session.init", fields{"version": "2.0", "client_name": "tak-tests", "client_version": "1"}, "UNSUPPORTED_VERSION")
		c.Dropped()
	})
}

func TestProtocolCommandOrder(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		c := client.NewJSON(t, tr, telnetAddr(), wsAddr())
		c.Fail("seek.list", nil, "INIT_REQUIRED")
		c.Init()
		c.Fail("session.init", fields{"version": "1.0", "client_name": "tak-tests", "client_version": "1"}, "ALREADY_INITIALIZED")
		c.Fail("seek.list", nil, "NOT_AUTHENTICATED")
		c.Login("guest_token", guestToken(t))
		c.Fail("session.login", fields{"guest_token": guestToken(t)}, "ALREADY_LOGGED_IN")
	})
}
