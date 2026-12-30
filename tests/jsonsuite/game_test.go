package jsonsuite_test

import (
	"strings"
	"testing"

	"tak-tests/internal/client"
)

func over(t *testing.T, c *client.JSONClient, game int) client.Msg {
	t.Helper()
	return c.NextWhere("game.over", func(m client.Msg) bool { return m.Int("game") == game })
}

// gameWith starts a game with the seek's settings and returns the starts.
func gameWith(t *testing.T, tr client.Transport, seek fields) (white, black *client.JSONClient, game int, ws, bs client.Msg) {
	t.Helper()
	white, black = guest(t, tr), guest(t, tr)
	id := postSeek(t, white, seek)
	game = black.Do("seek.accept", fields{"seek": id}).Int("game")
	ws = white.NextWhere("game.start", func(m client.Msg) bool { return m.Int("game") == game })
	bs = black.NextWhere("game.start", func(m client.Msg) bool { return m.Int("game") == game })
	return
}

func TestGameStartSentToBothPlayers(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game, ws, bs := gameWith(t, tr, seek5)
		for _, m := range []client.Msg{ws, bs} {
			w, _ := m["white"].(map[string]any)
			b, _ := m["black"].(map[string]any)
			if w["username"] != white.Name || b["username"] != black.Name || m.Int("time") != 600000 || m.Int("increment") != 30000 {
				t.Errorf("game.start %s", m.Raw())
			}
		}
		resign(t, white, game)
	})
}

func TestGameStartContainsCorrectSize(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, _, game, ws, _ := gameWith(t, tr, fields{"size": 6, "time": 600000, "color": "white"})
		if ws.Int("size") != 6 || ws.Int("pieces") != 30 {
			t.Errorf("game.start %s", ws.Raw())
		}
		if s := white.NextWhere("game.state", func(m client.Msg) bool { return m.Int("game") == game }); s.Str("tps") != "x6/x6/x6/x6/x6/x6 1 1" {
			t.Errorf("game.state %s", s.Raw())
		}
		resign(t, white, game)
	})
}

func TestGameStartColorAssignment(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, _, game, ws, bs := gameWith(t, tr, fields{"size": 5, "time": 600000, "color": "white"})
		if ws.Str("color") != "white" || bs.Str("color") != "black" {
			t.Errorf("colors %s / %s", ws.Raw(), bs.Raw())
		}
		resign(t, white, game)
	})
}

func TestGamePlaceFlatFirstMove(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, _, game := startGame(t, tr)
		// The first placement is the opponent's flat.
		if s := move(t, white, game, "e5"); s.Str("last") != "e5" || s.Int("ply") != 1 || !strings.HasPrefix(s.Str("tps"), "x4,2/") {
			t.Errorf("state %s", s.Raw())
		}
		resign(t, white, game)
	})
}

func TestGamePlaceMoveEchoedToOpponent(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		move(t, white, game, "e5")
		if s := moved(t, black, game); s.Str("last") != "e5" || s.Str("turn") != "black" {
			t.Errorf("state %s", s.Raw())
		}
		resign(t, white, game)
	})
}

func TestGamePlaceCapstoneOnFirstMoveFails(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, _, game := startGame(t, tr)
		white.Fail("game.move", fields{"game": game, "move": "Ce5"}, "ILLEGAL_MOVE")
		resign(t, white, game)
	})
}

func TestGamePlaceWallOnFirstMoveFails(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, _, game := startGame(t, tr)
		white.Fail("game.move", fields{"game": game, "move": "Se5"}, "ILLEGAL_MOVE")
		resign(t, white, game)
	})
}

func TestGamePlaceMoveNotYourTurn(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		black.Fail("game.move", fields{"game": game, "move": "e5"}, "NOT_YOUR_TURN")
		resign(t, white, game)
	})
}

func TestGamePlaceOnOccupiedSquareFails(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		openingMoves(t, white, black, game)
		white.Fail("game.move", fields{"game": game, "move": "a1"}, "ILLEGAL_MOVE")
		resign(t, white, game)
	})
}

func TestGamePlaceCapstoneAfterOpening(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		openingMoves(t, white, black, game)
		if s := move(t, white, game, "Cb1"); s.Str("last") != "Cb1" {
			t.Errorf("state %s", s.Raw())
		}
		resign(t, white, game)
	})
}

func TestGamePlaceWallAfterOpening(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		openingMoves(t, white, black, game)
		if s := move(t, white, game, "Sb1"); s.Str("last") != "Sb1" {
			t.Errorf("state %s", s.Raw())
		}
		resign(t, white, game)
	})
}

// The server sends moves in the full form whatever form was sent.
func TestGameMoveStackBasic(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		openingMoves(t, white, black, game)
		if s := move(t, white, game, "a1>"); s.Str("last") != "1a1>1" {
			t.Errorf("state %s", s.Raw())
		}
		resign(t, white, game)
	})
}

func TestGameMoveStackOutOfBoundsFails(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		openingMoves(t, white, black, game)
		white.Fail("game.move", fields{"game": game, "move": "a1<"}, "ILLEGAL_MOVE")
		resign(t, white, game)
	})
}

func TestGameMoveFirstMoveFails(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, _, game := startGame(t, tr)
		white.Fail("game.move", fields{"game": game, "move": "e5>"}, "ILLEGAL_MOVE")
		resign(t, white, game)
	})
}

func TestGameRoadWinWhite(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		for i, ptn := range []string{"e5", "a1", "a2", "e4", "a3", "e3", "a4", "e2", "a5"} {
			mover, other := white, black
			if i%2 == 1 {
				mover, other = black, white
			}
			mover.Do("game.move", fields{"game": game, "move": ptn})
			if i < 8 {
				moved(t, other, game)
			}
		}
		for _, c := range []*client.JSONClient{white, black} {
			if m := over(t, c, game); m.Str("result") != "R-0" || m.Str("reason") != "road" || m.Str("winner") != white.Name {
				t.Errorf("game.over %s", m.Raw())
			}
		}
	})
}

func TestGameResignWhiteLoses(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		white.Do("game.resign", fields{"game": game})
		if m := over(t, black, game); m.Str("result") != "0-1" || m.Str("reason") != "resign" || m.Str("winner") != black.Name {
			t.Errorf("game.over %s", m.Raw())
		}
	})
}

func TestGameResignBlackLoses(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		black.Do("game.resign", fields{"game": game})
		if m := over(t, white, game); m.Str("result") != "1-0" || m.Str("winner") != white.Name {
			t.Errorf("game.over %s", m.Raw())
		}
	})
}

func TestGameListShowsActiveGame(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		watcher := guest(t, tr)
		white, _, game := startGame(t, tr)
		watcher.NextWhere("game.added", func(m client.Msg) bool { return m.Int("game") == game })
		watcher.Do("game.list", nil)
		found := false
		for _, g := range watcher.Next("game.list")["games"].([]any) {
			found = found || int(g.(map[string]any)["game"].(float64)) == game
		}
		if !found {
			t.Errorf("game.list lacks %d", game)
		}
		resign(t, white, game)
	})
}

func TestGameListRemoveOnGameEnd(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		watcher := guest(t, tr)
		white, _, game := startGame(t, tr)
		resign(t, white, game)
		watcher.NextWhere("game.removed", func(m client.Msg) bool { return m.Int("game") == game })
	})
}

// game.sync sends the game again: game.start with its moves, then the state.
func TestGameShowGame(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		openingMoves(t, white, black, game)
		white.Do("game.sync", fields{"game": game})
		start := white.Next("game.start")
		if moves, _ := start["moves"].([]any); len(moves) != 2 || moves[0] != "e5" || moves[1] != "a1" {
			t.Errorf("game.start %s", start.Raw())
		}
		if s := white.Next("game.state"); s.Str("change") != "sync" || s.Int("ply") != 2 {
			t.Errorf("game.state %s", s.Raw())
		}
		resign(t, white, game)
	})
}

// JSON has no square query: game.state's TPS shows every square.
func TestGameShowSquare(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		openingMoves(t, white, black, game)
		if s := move(t, white, game, "Sb1"); s.Str("tps") != "x4,2/x5/x5/x5/1,1S,x3 2 2" {
			t.Errorf("tps %s", s.Str("tps"))
		}
		resign(t, white, game)
	})
}
