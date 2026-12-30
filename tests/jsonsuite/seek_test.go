package jsonsuite_test

import (
	"testing"

	"tak-tests/internal/client"
)

// added waits for seek id's seek.added on c.
func added(t *testing.T, c *client.JSONClient, id int) client.Msg {
	t.Helper()
	return c.NextWhere("seek.added", func(m client.Msg) bool { return m.Int("seek") == id })
}

// A seek's record carries what was asked for, in ms and half flats. A
// guest's seek is unrated unless it asks otherwise.
func TestSeekPost(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, b := guest(t, tr), guest(t, tr)
		id := a.Do("seek.create", fields{"size": 5, "time": 600000, "increment": 30000}).Int("seek")
		m := added(t, b, id)
		for k, want := range map[string]any{"size": 5.0, "time": 600000.0, "increment": 30000.0, "color": "any", "half_komi": 0.0,
			"pieces": 21.0, "capstones": 1.0, "rated": false, "tournament": false, "opening": "swap"} {
			if m[k] != want {
				t.Errorf("%s = %v, want %v in %s", k, m[k], want, m.Raw())
			}
		}
		if p, _ := m["player"].(map[string]any); p["username"] != a.Name {
			t.Errorf("player %v", m["player"])
		}
	})
}

func TestSeekWithColor(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, b := guest(t, tr), guest(t, tr)
		id := a.Do("seek.create", fields{"size": 5, "time": 600000, "color": "black"}).Int("seek")
		if m := added(t, b, id); m.Str("color") != "black" {
			t.Errorf("got %s", m.Raw())
		}
		a.Fail("seek.create", fields{"size": 5, "time": 600000, "color": "W"}, "INVALID_FIELD")
	})
}

func TestSeekWithKomiAndPieces(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, b := guest(t, tr), guest(t, tr)
		id := a.Do("seek.create", fields{"size": 6, "time": 900000, "half_komi": 4, "pieces": 25, "capstones": 0}).Int("seek")
		if m := added(t, b, id); m.Int("half_komi") != 4 || m.Int("pieces") != 25 || m.Int("capstones") != 0 {
			t.Errorf("got %s", m.Raw())
		}
		a.Fail("seek.create", fields{"size": 6, "time": 900000, "half_komi": 9}, "INVALID_FIELD")
	})
}

// Sizes 3 to 8 have their default pieces; others are refused, not clamped.
func TestSeekAllBoardSizes(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a := guest(t, tr)
		for size, pieces := range map[int]int{3: 10, 4: 15, 5: 21, 6: 30, 7: 40, 8: 50} {
			id := a.Do("seek.create", fields{"size": size, "time": 600000}).Int("seek")
			if m := added(t, a, id); m.Int("pieces") != pieces {
				t.Errorf("size %d: %s", size, m.Raw())
			}
			a.Do("seek.cancel", fields{"seek": id})
		}
		a.Fail("seek.create", fields{"size": 9, "time": 600000}, "INVALID_FIELD")
	})
}

func TestSeekWithExtraTime(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, b := guest(t, tr), guest(t, tr)
		id := a.Do("seek.create", fields{"size": 6, "time": 600000, "extra_time_move": 35, "extra_time": 300000}).Int("seek")
		if m := added(t, b, id); m.Int("extra_time_move") != 35 || m.Int("extra_time") != 300000 {
			t.Errorf("got %s", m.Raw())
		}
	})
}

func TestSeekWithScaleIncrement(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, b := guest(t, tr), guest(t, tr)
		id := a.Do("seek.create", fields{"size": 6, "time": 600000, "increment": 10000, "increment_scales": true, "opening": "double_black_stack"}).Int("seek")
		if m := added(t, b, id); !m.Bool("increment_scales") || m.Str("opening") != "double_black_stack" {
			t.Errorf("got %s", m.Raw())
		}
	})
}

func TestSeekUnrated(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, b := guest(t, tr), guest(t, tr)
		id := a.Do("seek.create", fields{"size": 5, "time": 600000, "rated": false}).Int("seek")
		if m := added(t, b, id); m.Bool("rated") {
			t.Errorf("got %s", m.Raw())
		}
	})
}

// Guests can't play tournament games, so this needs an account.
func TestSeekTournament(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a := user(t, tr, 1)
		id := a.Do("seek.create", fields{"size": 5, "time": 600000, "tournament": true}).Int("seek")
		if m := added(t, a, id); !m.Bool("tournament") {
			t.Errorf("got %s", m.Raw())
		}
		a.Do("seek.cancel", fields{"seek": id})
		guest(t, tr).Fail("seek.create", fields{"size": 5, "time": 600000, "tournament": true}, "PERMISSION_DENIED")
	})
}

// seek.cancel takes the place of Seek 0.
func TestSeekCancel(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, b := guest(t, tr), guest(t, tr)
		id := postSeek(t, a, seek5)
		a.Do("seek.cancel", fields{"seek": id})
		b.NextWhere("seek.removed", func(m client.Msg) bool { return m.Int("seek") == id })
		a.Fail("seek.cancel", fields{"seek": id}, "NOT_FOUND")
	})
}

// A JSON player can have several seeks; a new one doesn't replace the old.
func TestSeekSeveralPerPlayer(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a := guest(t, tr)
		first, second := postSeek(t, a, seek5), postSeek(t, a, fields{"size": 6, "time": 900000})
		a.Do("seek.list", nil)
		m := a.Next("seek.list")
		ids := map[int]bool{}
		for _, s := range m["seeks"].([]any) {
			ids[int(s.(map[string]any)["seek"].(float64))] = true
		}
		if !ids[first] || !ids[second] {
			t.Errorf("seek.list %s, want %d and %d", m.Raw(), first, second)
		}
	})
}

func TestListSeeks(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a := guest(t, tr)
		id := postSeek(t, a, seek5)
		a.Do("seek.list", nil)
		found := false
		for _, s := range a.Next("seek.list")["seeks"].([]any) {
			found = found || int(s.(map[string]any)["seek"].(float64)) == id
		}
		if !found {
			t.Errorf("seek.list doesn't have %d", id)
		}
	})
}

// seek.list always answers with a list, which may be empty.
func TestListSeeksEmpty(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a := guest(t, tr)
		a.Do("seek.list", nil)
		if _, ok := a.Next("seek.list")["seeks"].([]any); !ok {
			t.Error("seeks is not a list")
		}
	})
}

func TestSeekAccept(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		resign(t, white, game)
		black.NextWhere("game.over", func(m client.Msg) bool { return m.Int("game") == game })
	})
}

// The accepted seek comes down for everyone.
func TestSeekAcceptRemovesAllSeeks(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, b, c := guest(t, tr), guest(t, tr), guest(t, tr)
		id := postSeek(t, a, seek5)
		game := b.Do("seek.accept", fields{"seek": id}).Int("game")
		for _, x := range []*client.JSONClient{a, c} {
			x.NextWhere("seek.removed", func(m client.Msg) bool { return m.Int("seek") == id })
		}
		resign(t, a, game)
	})
}

func TestSeekAcceptInvalidID(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		guest(t, tr).Fail("seek.accept", fields{"seek": 999999}, "NOT_FOUND")
	})
}

// The server treats your own seek as one you can't see: NOT_FOUND.
func TestSeekAcceptOwnSeek(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a := guest(t, tr)
		a.Fail("seek.accept", fields{"seek": postSeek(t, a, seek5)}, "NOT_FOUND")
	})
}

func TestSeekPrivateSeekOnlyOpponentCanAccept(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, b, c := guest(t, tr), guest(t, tr), guest(t, tr)
		id := a.Do("seek.create", fields{"size": 5, "time": 600000, "opponent": b.Name}).Int("seek")
		if m := added(t, b, id); m.Str("opponent") != b.Name {
			t.Errorf("got %s", m.Raw())
		}
		c.Fail("seek.accept", fields{"seek": id}, "PERMISSION_DENIED")
		game := b.Do("seek.accept", fields{"seek": id}).Int("game")
		resign(t, a, game)
	})
}

// finished plays a game to a resignation and returns its ID.
func finished(t *testing.T, white, black *client.JSONClient) int {
	t.Helper()
	_, _, game := startGameWith(t, white, black, seek5)
	resign(t, black, game)
	white.NextWhere("game.over", func(m client.Msg) bool { return m.Int("game") == game })
	return game
}

func TestSeekRematchCreatesSeek(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, b := guest(t, tr), guest(t, tr)
		game := finished(t, a, b)
		id := a.Do("seek.rematch", fields{"game": game}).Int("seek")
		m := added(t, b, id)
		if m.Int("rematch_of") != game || m.Str("opponent") != b.Name || m.Str("color") != "black" {
			t.Errorf("got %s", m.Raw())
		}
	})
}

// The second rematch accepts the first: a new game, colors swapped.
func TestSeekRematchBothPlayersAccepts(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, b := guest(t, tr), guest(t, tr)
		game := finished(t, a, b)
		a.Do("seek.rematch", fields{"game": game})
		next := b.Do("seek.rematch", fields{"game": game}).Int("game")
		start := a.NextWhere("game.start", func(m client.Msg) bool { return m.Int("game") == next })
		if start.Str("color") != "black" {
			t.Errorf("got %s", start.Raw())
		}
		resign(t, a, next)
	})
}
