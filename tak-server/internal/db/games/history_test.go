package games

import (
	"slices"
	"testing"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/dbtest"
)

// The games table has no NOT NULL constraints; a NULL reads as the zero
// value instead of failing the request.
func TestNullColumnsReadAsZero(t *testing.T) {
	conn := dbtest.NewGamesDB(t)
	if _, err := conn.Exec(`INSERT INTO games (id, date, player_white, player_black, notation, result, rating_white, opening)
		VALUES (1, NULL, 'alice', NULL, NULL, NULL, NULL, NULL)`); err != nil {
		t.Fatal(err)
	}
	s := NewStore(conn)
	ctx := t.Context()
	g, err := s.ByID(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if g.PlayerWhite != "alice" || g.PlayerBlack != "" || g.Notation != "" || g.Date != 0 || g.RatingWhite != 0 {
		t.Errorf("game = %+v", g)
	}
	items, total, err := s.History(ctx, Search{White: "alice", Mirror: true, Sort: "date", Limit: 10})
	if err != nil || total != 1 || len(items) != 1 {
		t.Errorf("History = %v, %d, %v", items, total, err)
	}
}

func TestPlayerPatterns(t *testing.T) {
	conn := dbtest.NewGamesDB(t)
	if _, err := conn.Exec(`INSERT INTO games (id, date, player_white, player_black, result) VALUES
		(1, 1, 'Under_score', 'x', 'R-0'),
		(2, 2, 'UnderXscore', 'x', 'R-0'),
		(3, 3, 'under_score_bot', 'x', 'R-0'),
		(4, 4, 'Bob', 'x', 'R-0')`); err != nil {
		t.Fatal(err)
	}
	s := NewStore(conn)
	for name, want := range map[string][]int{
		"under_score":  {1},       // exact, ignoring case
		"Under%":       {3, 2, 1}, // prefix
		"%score%":      {3, 2, 1},
		"under_score%": {3, 1}, // _ matches only itself
		"%bob":         {4},
		"Under":        nil, // no % means exact
	} {
		t.Run(name, func(t *testing.T) {
			items, total, err := s.History(t.Context(), Search{White: name, Sort: "id", Desc: true, Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			var ids []int
			for _, g := range items {
				ids = append(ids, g.ID)
			}
			if !slices.Equal(ids, want) || total != len(want) {
				t.Errorf("ids %v total %d, want %v", ids, total, want)
			}
		})
	}
}
