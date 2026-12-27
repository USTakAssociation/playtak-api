package game

import (
	"slices"
	"testing"
	"time"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/tak"
)

// lastTime is the last clock event c got, for comparing a state's clocks.
func lastTime(t *testing.T, c *client) protocol.GameTime {
	t.Helper()
	events := c.take()
	for i := len(events) - 1; i >= 0; i-- {
		if gt, ok := events[i].(protocol.GameTime); ok {
			return gt
		}
	}
	t.Fatalf("no clock event in %v", events)
	return protocol.GameTime{}
}

// oneState returns the single state c got since the last call.
func oneState(t *testing.T, c *client) protocol.GameState {
	t.Helper()
	states := c.takeStates()
	if len(states) != 1 {
		t.Fatalf("got %d states, want 1: %+v", len(states), states)
	}
	return states[0]
}

// Every change sends both players and the observers the whole live state.
func TestStateAfterEachChange(t *testing.T) {
	e := newEnv(t, Config{})
	g, a, ac, b, bc := e.start()
	_, obs := e.watch(1)
	ctx := t.Context()

	if err := g.Place(ctx, a.Name, "A1", tak.Flat); err != nil {
		t.Fatal(err)
	}
	clock := lastTime(t, ac)
	s := oneState(t, ac)
	want := protocol.GameState{
		GameID: 1, Ply: 1, Change: protocol.ChangeMove, Last: "a1", TPS: "x5/x5/x5/x5/2,x4 2 1",
		Turn: protocol.Black, WhiteTime: clock.White, BlackTime: clock.Black, ClockRunning: true,
	}
	if s != want {
		t.Errorf("after a move:\n got %+v\nwant %+v", s, want)
	}
	for _, c := range []*client{bc, obs} {
		if got := oneState(t, c); got != want {
			t.Errorf("the others got %+v", got)
		}
	}

	e.advance(5 * time.Second)
	steps := []struct {
		do    func() error
		check func(protocol.GameState) bool
		what  string
	}{
		{func() error { return g.OfferDraw(ctx, b.Name) }, func(s protocol.GameState) bool {
			return s.Change == protocol.ChangeDrawOffer && s.DrawOffer == b.Name
		}, "draw offered"},
		{func() error { return g.RemoveDraw(ctx, b.Name) }, func(s protocol.GameState) bool {
			return s.Change == protocol.ChangeDrawOffer && s.DrawOffer == ""
		}, "draw withdrawn"},
		{func() error { return g.RequestUndo(ctx, b.Name) }, func(s protocol.GameState) bool {
			return s.Change == protocol.ChangeUndoOffer && s.UndoOffer == b.Name
		}, "undo asked"},
		{func() error { return g.RemoveUndo(ctx, b.Name) }, func(s protocol.GameState) bool {
			return s.Change == protocol.ChangeUndoOffer && s.UndoOffer == ""
		}, "undo withdrawn"},
		{func() error { return g.GiveTime(ctx, b.Name) }, func(s protocol.GameState) bool {
			return s.Change == protocol.ChangeTimeGiven && s.WhiteTime > clock.White
		}, "time given"},
	}
	for _, step := range steps {
		if err := step.do(); err != nil {
			t.Fatalf("%s: %v", step.what, err)
		}
		if s := oneState(t, ac); !step.check(s) || s.Ply != 1 || s.Last != "" {
			t.Errorf("%s: %+v", step.what, s)
		}
		ac.take()
	}

	// Both ask, so the move is taken back: ply 0, but the clock keeps running.
	g.RequestUndo(ctx, a.Name)
	ac.takeStates()
	g.RequestUndo(ctx, b.Name)
	if s := oneState(t, ac); s.Change != protocol.ChangeUndo || s.Ply != 0 || s.Turn != protocol.White || !s.ClockRunning || s.UndoOffer != "" {
		t.Errorf("after the undo: %+v", s)
	}
}

// The state for a move that ends the game comes before the game over, with
// the clock stopped.
func TestStateOfTheWinningMove(t *testing.T) {
	e := newEnv(t, Config{})
	g, a, ac, b, _ := e.start()
	play(t, g, a.Name, b.Name, "E5", "A1", "B1", "A5", "C1", "B5", "D1", "C5")
	ac.take()
	ac.takeStates()
	if err := g.Place(t.Context(), a.Name, "E1", tak.Flat); err != nil {
		t.Fatal(err)
	}
	if s := oneState(t, ac); s.Last != "e1" || s.ClockRunning {
		t.Errorf("final state %+v, want e1 with the clock stopped", s)
	}
	if got := ac.take(); len(got) == 0 || got[len(got)-1] != (protocol.GameOver{GameID: 1, Result: "R-0", Reason: protocol.ReasonRoad, Winner: a.Name}) {
		t.Errorf("then %v", got)
	}
}

// Endings that aren't a move send no state, only the game over.
func TestNoStateForOtherEndings(t *testing.T) {
	e := newEnv(t, Config{})
	g, a, ac, _, _ := e.start()
	ac.takeStates()
	g.Resign(t.Context(), a.Name)
	if s := ac.takeStates(); len(s) != 0 {
		t.Errorf("states %+v for a resignation", s)
	}
}

func TestSnapshot(t *testing.T) {
	e := newEnv(t, Config{})
	g, a, _, b, _ := e.start()
	play(t, g, a.Name, b.Name, "A1", "E5", "B1")
	if err := g.Move(t.Context(), b.Name, "A1", "A2", []int{1}, false); err != nil {
		t.Fatal(err)
	}
	var snap protocol.GameSnapshot
	g.do(t.Context(), func() { snap = g.snapshot(protocol.Black) })
	if snap.Game != g.Info() || snap.Color != protocol.Black {
		t.Errorf("snapshot %+v", snap)
	}
	if want := []string{"a1", "e5", "b1", "1a1+1"}; !slices.Equal(snap.Moves, want) {
		t.Errorf("moves %q, want %q", snap.Moves, want)
	}
}
