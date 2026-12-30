package jsonsuite_test

import (
	"testing"

	"tak-tests/internal/client"
)

// timed plays the opening and one more move each, so the clock is running.
func timed(t *testing.T, white, black *client.JSONClient, game int) client.Msg {
	t.Helper()
	openingMoves(t, white, black, game)
	move(t, white, game, "b1")
	moved(t, black, game)
	s := move(t, black, game, "d5")
	moved(t, white, game)
	return s
}

// JSON times are always ms, so text v0's seconds and v1's ms map here.
func TestClockTimesAreMilliseconds(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		s := move(t, white, game, "e5")
		// The 30s increment applies from the first move.
		if w, b := s.Int("white_time"), s.Int("black_time"); w < 620000 || w > 630000 || b != 600000 {
			t.Errorf("times %d/%d, want about 630000/600000", w, b)
		}
		moved(t, black, game)
		resign(t, white, game)
	})
}

func TestClockNotRunningBeforeFirstMove(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black := guest(t, tr), guest(t, tr)
		id := postSeek(t, white, seek5)
		game := black.Do("seek.accept", fields{"seek": id}).Int("game")
		s := white.NextWhere("game.state", func(m client.Msg) bool { return m.Int("game") == game })
		if s.Str("change") != "sync" || s.Bool("clock_running") || s.Int("white_time") != 600000 {
			t.Errorf("first state %s", s.Raw())
		}
		resign(t, white, game)
	})
}

func TestClockTimeSentAfterEachMove(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		for i, ptn := range []string{"e5", "a1", "b1"} {
			mover, other := white, black
			if i%2 == 1 {
				mover, other = black, white
			}
			for _, s := range []client.Msg{move(t, mover, game, ptn), moved(t, other, game)} {
				if _, ok := s["white_time"]; !ok {
					t.Errorf("state without times %s", s.Raw())
				}
				if _, ok := s["black_time"]; !ok {
					t.Errorf("state without times %s", s.Raw())
				}
			}
		}
		resign(t, white, game)
	})
}

func TestClockIncrementAppliedAfterMove(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGameWith(t, guest(t, tr), guest(t, tr), fields{"size": 5, "time": 600000, "increment": 60000, "color": "white"})
		openingMoves(t, white, black, game)
		if s := move(t, white, game, "b1"); s.Int("white_time") < 600000 {
			t.Errorf("white_time %d after a 60s increment, want >= 600000", s.Int("white_time"))
		}
		resign(t, white, game)
	})
}

func TestClockGiveTimeOnce(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		white.Fail("game.give_time", fields{"game": game}, "CLOCK_NOT_STARTED")
		timed(t, white, black, game)
		white.Do("game.give_time", fields{"game": game})
		for _, c := range []*client.JSONClient{white, black} {
			c.NextWhere("game.state", func(m client.Msg) bool { return m.Str("change") == "time_given" })
		}
		white.Fail("game.give_time", fields{"game": game}, "COOLDOWN")
		resign(t, white, game)
	})
}

func TestClockGiveTimeUpdatesClockMessage(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		before := timed(t, white, black, game).Int("black_time")
		white.Do("game.give_time", fields{"game": game})
		s := black.NextWhere("game.state", func(m client.Msg) bool { return m.Str("change") == "time_given" })
		// Black's clock is stopped, so the gain is the full 15 seconds.
		if got := s.Int("black_time") - before; got != 15000 {
			t.Errorf("black_time went from %d to %d, want +15000", before, s.Int("black_time"))
		}
		resign(t, white, game)
	})
}
