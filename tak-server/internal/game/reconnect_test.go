package game

import (
	"errors"
	"slices"
	"testing"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/online"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/seek"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/tak"
)

// jsonClient is a fake JSON session.
type jsonClient struct{ client }

func (*jsonClient) JSON() bool { return true }

func isAway(ev protocol.Event) bool { _, ok := ev.(protocol.PlayerAway); return ok }

// snapshotIn returns the GameSnapshot among events.
func snapshotIn(events []protocol.Event) (protocol.GameSnapshot, bool) {
	for _, ev := range events {
		if s, ok := ev.(protocol.GameSnapshot); ok {
			return s, true
		}
	}
	return protocol.GameSnapshot{}, false
}

// The JSON connection that accepted a seek follows the game at once; the
// player's other JSON connections only once attached. The player is away
// when none of their connections follows the game.
func TestJSONPlayerAttaches(t *testing.T) {
	e := newEnv(t, Config{})
	ctx := t.Context()
	a, ac := e.login(0)
	b := e.players.Guest("")
	acting, other := &jsonClient{}, &jsonClient{}
	e.players.Attach(b, acting)
	e.players.Attach(b, other)
	sk := e.seek(a, ac, std5, "")
	g, err := e.m.Accept(ctx, b, acting, sk.ID)
	if err != nil {
		t.Fatal(err)
	}
	settle(g)
	if snap, ok := snapshotIn(acting.take()); !ok || snap.Color != protocol.Black {
		t.Errorf("accepting connection got %+v, want the game start", snap)
	}
	if s := acting.takeStates(); len(s) != 1 || s[0].Change != protocol.ChangeSync {
		t.Errorf("accepting connection's states %+v, want one sync", s)
	}
	if got := ac.take(); slices.ContainsFunc(got, isAway) {
		t.Errorf("white got %v at the start", got)
	}
	for _, c := range []*client{ac, &acting.client, &other.client} {
		if !slices.EqualFunc(c.games, [][]int{{1}}, slices.Equal) {
			t.Errorf("session.games %v, want [[1]]", c.games)
		}
	}

	if err := g.Place(ctx, a.Name, "A1", tak.Flat); err != nil {
		t.Fatal(err)
	}
	if s := acting.takeStates(); len(s) != 1 || s[0].Last != "a1" {
		t.Errorf("attached connection's states %+v", s)
	}
	if got := other.take(); slices.ContainsFunc(got, func(ev protocol.Event) bool { _, ok := ev.(protocol.GameListAdded); return !ok }) {
		t.Errorf("unattached connection got game events: %v", got)
	}

	if err := g.Attach(ctx, b.Name, other); err != nil {
		t.Fatal(err)
	}
	if snap, ok := snapshotIn(other.take()); !ok || !slices.Equal(snap.Moves, []string{"a1"}) {
		t.Errorf("attach sent %+v", snap)
	}
	if err := g.Detach(ctx, b.Name, acting); err != nil {
		t.Fatal(err)
	}
	if got := ac.take(); slices.ContainsFunc(got, isAway) {
		t.Errorf("away with a connection still attached: %v", got)
	}
	if err := g.Detach(ctx, b.Name, other); err != nil {
		t.Fatal(err)
	}
	if err := g.Detach(ctx, b.Name, other); err != ErrNotAttached {
		t.Errorf("second detach: %v, want ErrNotAttached", err)
	}
	if got := ac.take(); !slices.Contains(got, protocol.Event(protocol.PlayerAway{GameID: 1, Name: b.Name, ReconnectMS: 60_000})) {
		t.Errorf("white got %v; want b away after detaching both", got)
	}
	if err := g.Attach(ctx, b.Name, other); err != nil {
		t.Fatal(err)
	}
	if got := ac.take(); !slices.Contains(got, protocol.Event(protocol.PlayerBack{GameID: 1, Name: b.Name})) {
		t.Errorf("white got %v; want b back", got)
	}
	g.Resign(ctx, a.Name)
	settle(g)
	if !slices.EqualFunc(other.games, [][]int{{1}, nil}, slices.Equal) {
		t.Errorf("session.games %v, want the game, then none", other.games)
	}
}

// The JSON connection that posted the seek follows the game too. If it
// closed before the seek was accepted, the poster is away from the start,
// even with another connection open.
func TestJSONPosterAttaches(t *testing.T) {
	for _, closed := range []bool{false, true} {
		e := newEnv(t, Config{})
		a := e.players.Guest("")
		poster, other := &jsonClient{}, &jsonClient{}
		e.players.Attach(a, poster)
		e.players.Attach(a, other)
		b, bc := e.login(0)
		sk, err := e.seeks.Post(poster, seek.Request{Creator: a.Name, Settings: std5})
		if err != nil {
			t.Fatal(err)
		}
		if closed {
			e.players.Detach(a, poster)
		}
		g, err := e.m.Accept(t.Context(), b, bc, sk.ID)
		if err != nil {
			t.Fatal(err)
		}
		settle(g)
		_, started := snapshotIn(poster.take())
		away := slices.ContainsFunc(bc.take(), isAway)
		if started == closed || away != closed {
			t.Errorf("poster's connection closed %v: it got the start %v, opponent told away %v", closed, started, away)
		}
	}
}

// A JSON player can be in several games at once; a text connection only
// in one. A ban forfeits them all.
func TestJSONPlayerInSeveralGames(t *testing.T) {
	e := newEnv(t, Config{})
	ctx := t.Context()
	j := e.players.Guest("")
	jc := &jsonClient{}
	e.players.Attach(j, jc)
	var posters []*online.Player
	var conns []*client
	for range 2 {
		p, c := e.login(0)
		if _, err := e.m.Accept(ctx, j, jc, e.seek(p, c, std5, "").ID); err != nil {
			t.Fatal(err)
		}
		posters, conns = append(posters, p), append(conns, c)
	}
	if ids := e.m.GamesOf(j.Name); !slices.Equal(ids, []int{1, 2}) {
		t.Errorf("games %v, want [1 2]", ids)
	}
	// A text player in a game can't start another.
	p, c := e.login(0)
	sk := e.seek(p, c, std5, "")
	if _, err := e.m.Accept(ctx, posters[0], conns[0], sk.ID); !errors.Is(err, ErrGamesInProgress) {
		t.Errorf("text player's second game: %v, want ErrGamesInProgress", err)
	}

	if had, err := e.m.Forfeit(ctx, j.Name); !had || err != nil {
		t.Fatalf("forfeit: %v %v", had, err)
	}
	for _, g := range []*Game{e.m.Game(1), e.m.Game(2)} {
		if g != nil {
			settle(g)
		}
	}
	if got := len(e.results.get()); got != 2 {
		t.Errorf("%d results after the ban, want 2", got)
	}
}
