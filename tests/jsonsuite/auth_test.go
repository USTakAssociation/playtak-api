package jsonsuite_test

import (
	"net/http"
	"regexp"
	"testing"

	"tak-tests/internal/client"
)

func TestAuthGuestLogin(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		c := connect(t, tr)
		w := c.Login("guest_token", client.GuestToken(t, httpAddr()))
		if !regexp.MustCompile(`^Guest\d+$`).MatchString(w.Str("username")) || len(w["roles"].([]any)) != 0 {
			t.Errorf("welcome %s", w.Raw())
		}
	})
}

func TestGuestNamesAreUnique(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		if a, b := guest(t, tr), guest(t, tr); a.Name == b.Name {
			t.Errorf("two guests named %s", a.Name)
		}
	})
}

// The same guest token on another connection is the same guest.
func TestAuthGuestTokenRejoin(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		token := client.GuestToken(t, httpAddr())
		a := connect(t, tr)
		a.Login("guest_token", token)
		b := connect(t, tr)
		if b.Login("guest_token", token); a.Name != b.Name {
			t.Errorf("rejoined as %s, want %s", b.Name, a.Name)
		}
	})
}

func TestAuthNamedLogin(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		name, _ := testUser(t, 1)
		if c := user(t, tr, 1); c.Name != name {
			t.Errorf("logged in as %s", c.Name)
		}
	})
}

func TestAuthNamedLoginWrongPassword(t *testing.T) {
	name, _ := testUser(t, 1)
	if code, m := client.REST(t, httpAddr(), http.MethodPost, "/v1/auth/login", "", fields{"username": name, "password": "wrong"}); code != http.StatusUnauthorized || m.Str("error") != "invalid_credentials" {
		t.Errorf("login: %d %v", code, m)
	}
	both(t, func(t *testing.T, tr client.Transport) {
		connect(t, tr).Fail("session.login", fields{"token": "not-a-token"}, "AUTH_FAILED")
	})
}

func TestAuthNamedLoginNonExistentUser(t *testing.T) {
	if code, _ := client.REST(t, httpAddr(), http.MethodPost, "/v1/auth/login", "", fields{"username": "nosuchuser99", "password": "password"}); code != http.StatusUnauthorized {
		t.Errorf("login: %d", code)
	}
}

func TestAuthNamedLoginShortUsername(t *testing.T) {
	if code, _ := client.REST(t, httpAddr(), http.MethodPost, "/v1/auth/login", "", fields{"username": "ab", "password": "password"}); code != http.StatusUnauthorized {
		t.Errorf("login: %d", code)
	}
}

// JSON allows several connections per player: a second login leaves the
// first one working.
func TestAuthDoubleLoginDisconnectsFirst(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, b := user(t, tr, 2), user(t, tr, 2)
		a.Do("session.ping", nil)
		b.Do("session.ping", nil)
	})
}

// A JSON login closes the player's text connection.
func TestAuthDoubleLoginFirstConnectionClosed(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		name, password := testUser(t, 3)
		text := client.New(t, telnetAddr())
		client.LoginUser(t, text, name, password)
		user(t, tr, 3)
		text.ExpectAny("Message You've logged in from another window. Disconnecting")
	})
}

// Change the password and back, over REST.
func TestAuthChangePassword(t *testing.T) {
	name, password := testUser(t, 1)
	token := client.AccessToken(t, httpAddr(), name, password)
	code, m := client.REST(t, httpAddr(), http.MethodPost, "/v1/auth/password", token, fields{"currentPassword": password, "newPassword": "changed1"})
	if code != http.StatusOK {
		t.Fatalf("change: %d %v", code, m)
	}
	code, _ = client.REST(t, httpAddr(), http.MethodPost, "/v1/auth/password", m.Str("accessToken"), fields{"currentPassword": "changed1", "newPassword": password})
	if code != http.StatusOK {
		t.Fatalf("change back: %d", code)
	}
}

func TestAuthChangePasswordWrongOld(t *testing.T) {
	name, password := testUser(t, 1)
	token := client.AccessToken(t, httpAddr(), name, password)
	if code, m := client.REST(t, httpAddr(), http.MethodPost, "/v1/auth/password", token, fields{"currentPassword": "wrong1", "newPassword": "changed1"}); code != http.StatusUnauthorized || m.Str("error") != "invalid_credentials" {
		t.Errorf("change: %d %v", code, m)
	}
}

func register(t *testing.T, name, email string) (int, client.Msg) {
	t.Helper()
	return client.REST(t, httpAddr(), http.MethodPost, "/v1/auth/register", "", fields{"username": name, "email": email})
}

func TestAuthRegistrationBadFormat(t *testing.T) {
	if code, m := register(t, "a b", "x@example.com"); code != http.StatusBadRequest || m.Str("error") != "invalid_username" {
		t.Errorf("register: %d %v", code, m)
	}
}

func TestAuthRegistrationGuestInName(t *testing.T) {
	if code, m := register(t, "myguest", "x@example.com"); code != http.StatusBadRequest || m.Str("error") != "guest_name" {
		t.Errorf("register: %d %v", code, m)
	}
}

func TestAuthRegistrationNameTaken(t *testing.T) {
	name, _ := testUser(t, 1)
	if code, m := register(t, name, "x@example.com"); code != http.StatusConflict || m.Str("error") != "name_taken" {
		t.Errorf("register: %d %v", code, m)
	}
}
