package jsonsuite_test

import (
	"testing"

	"tak-tests/internal/client"
)

func TestUndoRequestSentToOpponent(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		openingMoves(t, white, black, game)
		white.Do("game.request_undo", fields{"game": game})
		if s := change(t, black, game, "undo_offer"); s.Str("undo_offer") != white.Name {
			t.Errorf("state %s", s.Raw())
		}
		resign(t, white, game)
	})
}

// undone has white request and black accept an undo of black's last move.
func undone(t *testing.T, white, black *client.JSONClient, game int) {
	t.Helper()
	white.Do("game.request_undo", fields{"game": game})
	change(t, black, game, "undo_offer")
	black.Do("game.request_undo", fields{"game": game})
}

func TestUndoAcceptedRollsBackMove(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		openingMoves(t, white, black, game)
		undone(t, white, black, game)
		for _, c := range []*client.JSONClient{white, black} {
			if s := change(t, c, game, "undo"); s.Int("ply") != 1 || s.Str("turn") != "black" || s.Str("undo_offer") != "" {
				t.Errorf("state %s", s.Raw())
			}
		}
		resign(t, white, game)
	})
}

func TestUndoObserverAlsoNotified(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		openingMoves(t, white, black, game)
		obs := guest(t, tr)
		obs.Do("game.observe", fields{"game": game})
		undone(t, white, black, game)
		if s := change(t, obs, game, "undo"); s.Int("ply") != 1 {
			t.Errorf("state %s", s.Raw())
		}
		resign(t, white, game)
	})
}

func TestUndoBeforeAnyMoveFails(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, _, game := startGame(t, tr)
		white.Fail("game.request_undo", fields{"game": game}, "NOTHING_TO_UNDO")
		resign(t, white, game)
	})
}

func TestUndoRemoveUndo(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		openingMoves(t, white, black, game)
		white.Do("game.request_undo", fields{"game": game})
		change(t, black, game, "undo_offer")
		white.Do("game.withdraw_undo", fields{"game": game})
		if s := change(t, black, game, "undo_offer"); s.Str("undo_offer") != "" {
			t.Errorf("request still open: %s", s.Raw())
		}
		resign(t, white, game)
	})
}

func TestUndoClearedByNewMove(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		openingMoves(t, white, black, game)
		black.Do("game.request_undo", fields{"game": game})
		change(t, white, game, "undo_offer")
		if s := move(t, white, game, "b1"); s.Str("undo_offer") != "" {
			t.Errorf("request survived a move: %s", s.Raw())
		}
		white.Fail("game.withdraw_undo", fields{"game": game}, "NO_OPEN_OFFER")
		black.Fail("game.withdraw_undo", fields{"game": game}, "NO_OPEN_OFFER")
		resign(t, white, game)
	})
}
