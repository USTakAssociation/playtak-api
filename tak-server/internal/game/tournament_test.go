package game

import (
	"errors"
	"testing"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/seek"
)

func TestTournamentRules(t *testing.T) {
	e := newEnv(t, Config{})
	ctx := t.Context()
	// alice and bob play JSON, so each can hold several seeks.
	alice, bob := &jsonClient{}, &jsonClient{}
	a, _ := e.member("alice")
	e.players.Attach(a, alice)
	b, _ := e.member("bob")
	e.players.Attach(b, bob)
	tourney := std5
	tourney.Tournament = true
	post := func(l Listener, name string, s protocol.GameSettings) seek.Seek {
		t.Helper()
		sk, err := e.seeks.Create(l, seek.Request{Creator: name, Settings: s})
		if err != nil {
			t.Fatal(err)
		}
		return sk
	}
	tSeek := post(alice, a.Name, tourney)
	post(alice, a.Name, std5)
	post(bob, b.Name, std5)

	guest, gc := e.login(0)
	if _, err := e.m.Accept(ctx, guest, gc, tSeek.ID); err != ErrNoTournament {
		t.Errorf("guest accepting a tournament seek: %v", err)
	}
	// carol is in a game, so she can't start a tournament game.
	c, cc := e.member("carol")
	d, dc := e.member("dave")
	if _, err := e.m.Accept(ctx, c, cc, e.seek(d, dc, std5, "").ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.Accept(ctx, c, cc, tSeek.ID); !errors.Is(err, ErrGamesInProgress) {
		t.Errorf("busy player accepting a tournament seek: %v", err)
	}

	if _, err := e.m.Accept(ctx, b, bob, tSeek.ID); err != nil {
		t.Fatal(err)
	}
	for _, s := range e.seeks.List() {
		if s.Creator == a.Name || s.Creator == b.Name {
			t.Errorf("seek %+v left open after the tournament game started", s)
		}
	}
	if e.m.IfNoTournament(a.Name, func() {}) {
		t.Error("alice may post seeks during a tournament game")
	}
	e2, e2c := e.member("erin")
	if _, err := e.m.Accept(ctx, a, alice, e.seek(e2, e2c, std5, "").ID); err != ErrTournamentInProgress {
		t.Errorf("accepting during a tournament game: %v", err)
	}
	g := e.m.onlyGame(a.Name)
	g.Resign(ctx, a.Name)
	settle(g)
	if !e.m.IfNoTournament(a.Name, func() {}) {
		t.Error("alice still can't post after the tournament game ended")
	}
}
