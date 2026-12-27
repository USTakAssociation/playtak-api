package game

import (
	"errors"
	"testing"
)

// While draining, no new game starts, and the games in progress are
// counted until they end.
func TestDrain(t *testing.T) {
	e := newEnv(t, Config{})
	g, a, _, _, _ := e.start()
	if n := e.m.InProgress(); n != 1 {
		t.Fatalf("InProgress %d, want 1", n)
	}
	if !e.m.Drain(true) || e.m.Drain(true) || !e.m.Draining() {
		t.Fatal("Drain(true) should change the state once")
	}
	c, cc := e.login(0)
	d, dc := e.login(0)
	sk := e.seek(c, cc, std5, "")
	if _, err := e.m.Accept(t.Context(), d, dc, sk.ID); !errors.Is(err, ErrDraining) {
		t.Fatalf("accept while draining: %v, want ErrDraining", err)
	}
	if err := g.Resign(t.Context(), a.Name); err != nil {
		t.Fatal(err)
	}
	settle(g)
	if n := e.m.InProgress(); n != 0 {
		t.Fatalf("InProgress %d after the game ended, want 0", n)
	}
	if !e.m.Drain(false) {
		t.Fatal("Drain(false) should end the drain")
	}
	if _, err := e.m.Accept(t.Context(), d, dc, sk.ID); err != nil {
		t.Fatalf("accept after the drain: %v", err)
	}
}
