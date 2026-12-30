package auth

import (
	"errors"
	"strings"
	"testing"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/players"
)

func TestAPIKeys(t *testing.T) {
	f := newFixture(t)
	f.svc.EnableLimits(false)
	bot := f.addPlayer(t, "mybot", "b@example.com", "password")
	f.store.SetFlag(t.Context(), "mybot", players.FlagBot, true)

	key, k, err := f.svc.CreateKey(t.Context(), bot.ID)
	if err != nil || !strings.HasPrefix(key, "ptk_") || k.Prefix != key[:8] || len(key) != 4+43 {
		t.Fatalf("CreateKey: %q %+v %v", key, k, err)
	}
	if r, err := f.svc.AuthenticateKey(t.Context(), key, "1.2.3.4"); err != nil || r.Name != "mybot" {
		t.Fatalf("AuthenticateKey: %v %v", r.Name, err)
	}
	if got, _ := f.svc.Key(t.Context(), bot.ID); got.LastUsedAt.IsZero() {
		t.Error("a login should set lastUsedAt")
	}

	// Replacing a key stops the old one at once.
	next, _, _ := f.svc.CreateKey(t.Context(), bot.ID)
	if _, err := f.svc.AuthenticateKey(t.Context(), key, "1.2.3.4"); !errors.Is(err, ErrAuthFailed) {
		t.Errorf("the old key: %v", err)
	}
	// A revoke, as on a ban, clears the key.
	if _, err := f.svc.RevokeAll(t.Context(), "mybot"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AuthenticateKey(t.Context(), next, "1.2.3.4"); !errors.Is(err, ErrAuthFailed) {
		t.Errorf("a key after RevokeAll: %v", err)
	}

	// Bad keys count against the per-IP failed-login limit.
	var rl *RateLimitError
	for range failuresPerIP + 1 {
		_, err = f.svc.AuthenticateKey(t.Context(), "ptk_nope", "5.6.7.8")
	}
	if !errors.As(err, &rl) {
		t.Errorf("after %d bad keys: %v, want rate limited", failuresPerIP+1, err)
	}
}
