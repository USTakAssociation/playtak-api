package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/auth"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/clientip"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/dbtest"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/players"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/email"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/moderation"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/online"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/seek"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

type mailbox chan string

func (m mailbox) Send(_ context.Context, _, _, body string) error { m <- body; return nil }

// closedClient records how it was closed.
type closedClient struct {
	fakeSession
	mu     sync.Mutex
	reason *transport.CloseReason
}

func (c *closedClient) DisconnectFor(reason transport.CloseReason, _ string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reason = &reason
}

// closed returns how the client was closed, or "open".
func (c *closedClient) closed() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.reason == nil {
		return "open"
	}
	return c.reason.String()
}

func newAccountServer(t *testing.T) (*httptest.Server, *players.Store, *online.Registry, mailbox) {
	t.Helper()
	srv, store, reg, mail, _ := newAdminServer(t)
	return srv, store, reg, mail
}

type noGames struct{}

func (noGames) Forfeit(context.Context, string) (bool, error) { return false, nil }

// broadcasts records admin broadcasts.
type broadcasts struct {
	mu    sync.Mutex
	lines []string
}

func (b *broadcasts) Broadcast(line string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lines = append(b.lines, line)
}

func newAdminServer(t *testing.T) (*httptest.Server, *players.Store, *online.Registry, mailbox, *broadcasts) {
	t.Helper()
	conn := dbtest.NewPlayersDB(t)
	store := players.NewStore(conn)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	mail := make(mailbox, 1)
	authSvc := auth.NewService(store, players.NewTokenStore(conn), mail, log)
	reg := online.NewRegistry()
	api := NewServer(authSvc, reg, seek.NewManager(), serviceKey, &clientip.Resolver{}, PublicData{}, log)
	api.Moderation = moderation.NewService(store, authSvc, noGames{}, reg, email.Log{Logger: log}, log)
	sent := &broadcasts{}
	api.Sessions = sent
	srv := httptest.NewServer(api.Handler())
	t.Cleanup(srv.Close)
	for _, name := range []string{"alice", "admin", "admin2"} {
		store.Create(t.Context(), name, name+"@example.com", passwordHash)
	}
	store.SetFlag(t.Context(), "admin", players.FlagAdmin, true)
	store.SetFlag(t.Context(), "admin2", players.FlagAdmin, true)
	return srv, store, reg, mail, sent
}

func attach(t *testing.T, reg *online.Registry, store *players.Store, name string) *closedClient {
	record, _ := store.ByName(t.Context(), name)
	c := &closedClient{}
	reg.Attach(reg.Acquire(record), c)
	return c
}

func accessToken(t *testing.T, srv *httptest.Server, name, password string) string {
	t.Helper()
	code, body := post(t, srv, "/v1/auth/login", map[string]string{"username": name, "password": password})
	if code != http.StatusOK {
		t.Fatalf("login %s: %d %v", name, code, body)
	}
	return body["accessToken"].(string)
}

func TestClientNameRequired(t *testing.T) {
	srv, _, _ := newTestServer(t)
	for _, name := range []string{"", "my client", strings.Repeat("a", 65)} {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/auth/guest", nil)
		if name != "" {
			req.Header.Set("X-Client-Name", name)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("X-Client-Name %q: status %d", name, resp.StatusCode)
		}
	}
	if code, _ := post(t, srv, "/v1/auth/guest", nil, "X-Client-Name", "PlayTakUI/3.4"); code != http.StatusOK {
		t.Errorf("valid name: %d", code)
	}
}

func TestCORS(t *testing.T) {
	srv, _, _ := newTestServer(t)
	req, _ := http.NewRequest(http.MethodOptions, srv.URL+"/v1/auth/login", nil)
	req.Header.Set("Origin", "https://example.com")
	req.Header.Set("Access-Control-Request-Method", "POST")
	req.Header.Set("Access-Control-Request-Headers", "content-type, x-client-name")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || resp.Header.Get("Access-Control-Allow-Origin") != "*" ||
		!strings.Contains(resp.Header.Get("Access-Control-Allow-Headers"), "X-Client-Name") {
		t.Errorf("preflight: %d %v", resp.StatusCode, resp.Header)
	}
	resp, _ = http.Get(srv.URL + "/health")
	resp.Body.Close()
	if resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Error("responses must allow any origin")
	}
}

func TestGuestTokenExpiry(t *testing.T) {
	srv, _, _ := newTestServer(t)
	_, body := post(t, srv, "/v1/auth/guest", nil)
	at, err := time.Parse(time.RFC3339, body["guestTokenExpiresAt"].(string))
	if err != nil || time.Until(at) < 8*time.Hour-time.Minute || time.Until(at) > 8*time.Hour {
		t.Errorf("guestTokenExpiresAt %v (%v), want 8 hours from now", body["guestTokenExpiresAt"], err)
	}
}

func TestPasswordReset(t *testing.T) {
	srv, store, reg, mail := newAccountServer(t)
	c := attach(t, reg, store, "alice")

	if code, _ := post(t, srv, "/v1/auth/reset/request", map[string]string{"username": "alice", "email": "wrong@example.com"}); code != http.StatusNoContent {
		t.Errorf("wrong email: %d, want the same 204", code)
	}
	post(t, srv, "/v1/auth/reset/request", map[string]string{"username": "alice", "email": "alice@example.com"})
	var token string
	select {
	case body := <-mail:
		token = strings.TrimPrefix(body, "Your reset token is ")
	case <-time.After(time.Second):
		t.Fatal("no reset email")
	}

	confirm := func(tok, password string) (int, map[string]any) {
		return post(t, srv, "/v1/auth/reset/confirm", map[string]string{"username": "alice", "token": tok, "password": password})
	}
	if code, body := confirm("nope", "newpass"); code != http.StatusBadRequest || body["error"] != "invalid_token" {
		t.Errorf("bad token: %d %v", code, body)
	}
	if code, body := confirm(token, "a b"); code != http.StatusBadRequest || body["error"] != "invalid_password" {
		t.Errorf("bad password: %d %v", code, body)
	}
	if code, body := confirm(token, "newpass"); code != http.StatusNoContent {
		t.Fatalf("confirm: %d %v", code, body)
	}
	if c.closed() != transport.CloseRevoked.String() {
		t.Errorf("connection closed with %q, want revoked", c.closed())
	}
	accessToken(t, srv, "alice", "newpass")
}

func TestChangePassword(t *testing.T) {
	srv, store, reg, _ := newAccountServer(t)
	c := attach(t, reg, store, "alice")
	token := accessToken(t, srv, "alice", "password")
	change := func(tok, current, next string) (int, map[string]any) {
		return post(t, srv, "/v1/auth/password", map[string]string{"currentPassword": current, "newPassword": next}, "Authorization", "Bearer "+tok)
	}
	if code, body := change("nope", "password", "newpass"); code != http.StatusUnauthorized || body["error"] != "invalid_token" {
		t.Errorf("no login: %d %v", code, body)
	}
	if code, body := change(token, "wrong", "newpass"); code != http.StatusUnauthorized || body["error"] != "invalid_credentials" {
		t.Errorf("wrong current: %d %v", code, body)
	}
	if code, body := change(token, "password", "a b"); code != http.StatusBadRequest || body["error"] != "invalid_password" {
		t.Errorf("bad new: %d %v", code, body)
	}
	code, body := change(token, "password", "newpass")
	if code != http.StatusOK || body["accessToken"] == nil || body["name"] != "alice" {
		t.Fatalf("change: %d %v", code, body)
	}
	if code, _ := change(token, "newpass", "other1"); code != http.StatusUnauthorized {
		t.Errorf("the old access token still works: %d", code)
	}
	if code, _ := change(body["accessToken"].(string), "newpass", "other1"); code != http.StatusOK {
		t.Errorf("the new access token: %d", code)
	}
	if c.closed() != "open" {
		t.Errorf("a player's own change closed their connection (%q)", c.closed())
	}
}

func TestAdminSetPassword(t *testing.T) {
	srv, store, reg, _ := newAccountServer(t)
	c := attach(t, reg, store, "alice")
	admin := accessToken(t, srv, "admin", "password")
	set := func(tok, name, password string) (int, map[string]any) {
		return post(t, srv, "/v1/admin/users/"+name+"/password", map[string]string{"password": password}, "Authorization", "Bearer "+tok)
	}
	for _, tc := range []struct {
		token, name, password string
		code                  int
		err                   string
	}{
		{accessToken(t, srv, "alice", "password"), "admin", "newpass", http.StatusForbidden, "forbidden"},
		{admin, "nobody", "newpass", http.StatusNotFound, "not_found"},
		{admin, "ALICE", "newpass", http.StatusNotFound, "not_found"}, // exact case only
		{admin, "admin2", "newpass", http.StatusForbidden, "forbidden"},
		{admin, "admin", "newpass", http.StatusForbidden, "forbidden"},
		{admin, "alice", "a b", http.StatusBadRequest, "invalid_password"},
	} {
		if code, body := set(tc.token, tc.name, tc.password); code != tc.code || body["error"] != tc.err {
			t.Errorf("set %s: %d %v, want %d %s", tc.name, code, body, tc.code, tc.err)
		}
	}
	if code, body := set(admin, "alice", "newpass"); code != http.StatusNoContent {
		t.Fatalf("set: %d %v", code, body)
	}
	if c.closed() != transport.CloseRevoked.String() {
		t.Errorf("connection closed with %q, want revoked", c.closed())
	}
	accessToken(t, srv, "alice", "newpass")
}
