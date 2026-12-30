package jsonsuite_test

import (
	"testing"

	"tak-tests/internal/client"
)

// observe has a new guest observe game and returns it with its game.start.
func observe(t *testing.T, tr client.Transport, game int) (*client.JSONClient, client.Msg) {
	t.Helper()
	obs := guest(t, tr)
	obs.Do("game.observe", fields{"game": game})
	start := obs.Next("game.start")
	if s := obs.Next("game.state"); s.Str("change") != "sync" {
		t.Errorf("state after observe %s", s.Raw())
	}
	return obs, start
}

func TestObserveReceivesObserveMessage(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, _, game := startGame(t, tr)
		_, start := observe(t, tr, game)
		if start.Int("game") != game || start.Str("color") != "" {
			t.Errorf("game.start %s", start.Raw())
		}
		resign(t, white, game)
	})
}

func TestObserveReceivesMoveHistory(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		openingMoves(t, white, black, game)
		_, start := observe(t, tr, game)
		if moves, _ := start["moves"].([]any); len(moves) != 2 {
			t.Errorf("game.start %s", start.Raw())
		}
		resign(t, white, game)
	})
}

func TestObserverReceivesLiveMoves(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, _, game := startGame(t, tr)
		obs, _ := observe(t, tr, game)
		move(t, white, game, "e5")
		if s := moved(t, obs, game); s.Str("last") != "e5" {
			t.Errorf("state %s", s.Raw())
		}
		resign(t, white, game)
	})
}

func TestObserverReceivesTimeUpdates(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		obs, _ := observe(t, tr, game)
		timed(t, white, black, game)
		white.Do("game.give_time", fields{"game": game})
		change(t, obs, game, "time_given")
		resign(t, white, game)
	})
}

func TestObserverReceivesGameOver(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, _, game := startGame(t, tr)
		obs, _ := observe(t, tr, game)
		resign(t, white, game)
		if m := over(t, obs, game); m.Str("reason") != "resign" {
			t.Errorf("game.over %s", m.Raw())
		}
	})
}

func TestObserveInvalidGameID(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		guest(t, tr).Fail("game.observe", fields{"game": 99999999}, "NOT_FOUND")
	})
}

// A player attaches to their own game; they can't observe it.
func TestObserveOwnGameDenied(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, _, game := startGame(t, tr)
		white.Fail("game.observe", fields{"game": game}, "PERMISSION_DENIED")
		resign(t, white, game)
	})
}

func TestObserveUnobservePath(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, _, game := startGame(t, tr)
		obs, _ := observe(t, tr, game)
		obs.Do("game.unobserve", fields{"game": game})
		resign(t, white, game)
	})
}

func TestObserveUnobserveStopsMoveEchoes(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, _, game := startGame(t, tr)
		obs, _ := observe(t, tr, game)
		obs.Do("game.unobserve", fields{"game": game})
		move(t, white, game, "e5")
		obs.Quiet(client.NoMessageWindow, "game.state", "game.over")
		resign(t, white, game)
	})
}

func TestObserveMultipleObservers(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, _, game := startGame(t, tr)
		o1, _ := observe(t, tr, game)
		o2, _ := observe(t, tr, game)
		move(t, white, game, "e5")
		moved(t, o1, game)
		moved(t, o2, game)
		resign(t, white, game)
	})
}
