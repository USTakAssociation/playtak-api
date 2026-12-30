package jsonsuite_test

import (
	"testing"

	"tak-tests/internal/client"
)

func change(t *testing.T, c *client.JSONClient, game int, what string) client.Msg {
	t.Helper()
	return c.NextWhere("game.state", func(m client.Msg) bool { return m.Int("game") == game && m.Str("change") == what })
}

func TestDrawOfferSentToOpponent(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		white.Do("game.offer_draw", fields{"game": game})
		if s := change(t, black, game, "draw_offer"); s.Str("draw_offer") != white.Name {
			t.Errorf("state %s", s.Raw())
		}
		resign(t, white, game)
	})
}

func agreeDraw(t *testing.T, tr client.Transport) (white, black *client.JSONClient, game int) {
	t.Helper()
	white, black, game = startGame(t, tr)
	white.Do("game.offer_draw", fields{"game": game})
	change(t, black, game, "draw_offer")
	black.Do("game.offer_draw", fields{"game": game})
	return
}

func TestDrawAcceptedEndsGame(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := agreeDraw(t, tr)
		for _, c := range []*client.JSONClient{white, black} {
			if m := over(t, c, game); m.Str("reason") != "agreement" {
				t.Errorf("game.over %s", m.Raw())
			}
		}
	})
}

func TestDrawResultIsHalfHalf(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, _, game := agreeDraw(t, tr)
		if m := over(t, white, game); m.Str("result") != "1/2-1/2" || m.Str("winner") != "" {
			t.Errorf("game.over %s", m.Raw())
		}
	})
}

func TestDrawRemoveDraw(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		white.Do("game.offer_draw", fields{"game": game})
		change(t, black, game, "draw_offer")
		white.Do("game.withdraw_draw", fields{"game": game})
		if s := change(t, black, game, "draw_offer"); s.Str("draw_offer") != "" {
			t.Errorf("offer still open: %s", s.Raw())
		}
		white.Fail("game.withdraw_draw", fields{"game": game}, "NO_OPEN_OFFER")
		resign(t, white, game)
	})
}

func TestDrawNotAcceptedBySamePlayer(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		white.Do("game.offer_draw", fields{"game": game})
		white.Reply(white.Send("game.offer_draw", fields{"game": game}))
		black.Quiet(client.NoMessageWindow, "game.over")
		resign(t, white, game)
	})
}

func TestDrawGameListRemovedAfterDraw(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		watcher := guest(t, tr)
		_, _, game := agreeDraw(t, tr)
		watcher.NextWhere("game.removed", func(m client.Msg) bool { return m.Int("game") == game })
	})
}
