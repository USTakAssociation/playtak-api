package games

import (
	"context"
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
	ctx := context.Background()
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
