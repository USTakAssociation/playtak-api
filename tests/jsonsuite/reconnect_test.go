package jsonsuite_test

import (
	"slices"
	"testing"

	"tak-tests/internal/client"
)

// userGame starts a game between test users 1 (white) and 2.
func userGame(t *testing.T, tr client.Transport, seek fields) (white, black *client.JSONClient, game int) {
	t.Helper()
	return startGameWith(t, user(t, tr, 1), user(t, tr, 2), seek)
}

func away(t *testing.T, c *client.JSONClient, game int) client.Msg {
	t.Helper()
	return c.NextWhere("game.player_away", func(m client.Msg) bool { return m.Int("game") == game })
}

func TestReconnectDisconnectMessageSentToOpponent(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := userGame(t, tr, seek5)
		white.Close()
		if m := away(t, black, game); m.Str("username") != white.Name || m.Int("reconnect_ms") != 120000 {
			t.Errorf("player_away %s", m.Raw())
		}
		resign(t, black, game)
	})
}

// rejoin logs test user 1 in again and attaches to game.
func rejoin(t *testing.T, tr client.Transport, game int) (*client.JSONClient, client.Msg) {
	t.Helper()
	name, password := testUser(t, 1)
	c := connect(t, tr)
	w := c.Login("token", client.AccessToken(t, httpAddr(), name, password))
	games, _ := w["games"].([]any)
	if !slices.Contains(games, any(float64(game))) {
		t.Errorf("welcome %s lacks game %d", w.Raw(), game)
	}
	c.Do("game.attach", fields{"game": game})
	return c, c.Next("game.start")
}

func TestReconnectRejoinRestoresGameState(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := userGame(t, tr, seek5)
		openingMoves(t, white, black, game)
		move(t, white, game, "b1")
		moved(t, black, game)
		white.Close()
		away(t, black, game)
		c, start := rejoin(t, tr, game)
		if moves, _ := start["moves"].([]any); len(moves) != 3 || start.Str("color") != "white" {
			t.Errorf("game.start %s", start.Raw())
		}
		if s := c.Next("game.state"); s.Int("ply") != 3 || s.Str("turn") != "black" {
			t.Errorf("state %s", s.Raw())
		}
		resign(t, c, game)
	})
}

func TestReconnectRejoinNotifiesOpponent(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := userGame(t, tr, seek5)
		white.Close()
		away(t, black, game)
		c, _ := rejoin(t, tr, game)
		if m := black.NextWhere("game.player_back", func(m client.Msg) bool { return m.Int("game") == game }); m.Str("username") != c.Name {
			t.Errorf("player_back %s", m.Raw())
		}
		resign(t, black, game)
	})
}

func TestReconnectDisconnectAfterGracePeriodAbandonsTournamentGame(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := userGame(t, tr, fields{"size": 5, "time": 600000, "increment": 30000, "color": "white", "tournament": true})
		white.Close()
		if m := away(t, black, game); m.Int("reconnect_ms") != 900000 {
			t.Errorf("player_away %s, want 900000 ms in a tournament game", m.Raw())
		}
		resign(t, black, game)
	})
}

func TestReconnectSeeksRemovedOnDisconnect(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, b := guest(t, tr), guest(t, tr)
		id := postSeek(t, a, seek5)
		b.NextWhere("seek.added", func(m client.Msg) bool { return m.Int("seek") == id })
		a.Close()
		b.NextWhere("seek.removed", func(m client.Msg) bool { return m.Int("seek") == id })
	})
}
