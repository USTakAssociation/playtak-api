package players

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// PublicRating is a player's rating as the ratings API shows it. The JSON
// names are the column names the API has always returned.
type PublicRating struct {
	Name          string   `json:"name"`
	Rating        float64  `json:"rating"`
	RatedGames    int      `json:"ratedgames"`
	MaxRating     float64  `json:"maxrating"`
	Participation *float64 `json:"participation_rating"`
	IsBot         bool     `json:"isbot"`
}

const selectPublicRating = `
	SELECT COALESCE(name, ''), COALESCE(rating, 0), COALESCE(ratedgames, 0), COALESCE(maxrating, 0), participation_rating, COALESCE(isbot, 0)
	FROM players`

// RankedRating is a row of the ratings listing. Rank is the player's place by
// participation rating among all listed players, whatever the filters, sort
// or page; it is null for bots and players without a participation rating.
type RankedRating struct {
	PublicRating
	Rank *int `json:"rank"`
}

// rankedRatings is the whole listing, ranked before any filter so filters
// can't change the numbers. id breaks ties between names differing only in
// case.
const rankedRatings = `
	WITH ranked AS (
		SELECT id, COALESCE(name, '') AS name, COALESCE(rating, 0) AS rating, COALESCE(ratedgames, 0) AS ratedgames,
			COALESCE(maxrating, 0) AS maxrating, participation_rating, COALESCE(isbot, 0) AS isbot,
			CASE WHEN COALESCE(isbot, 0) = 0 AND participation_rating IS NOT NULL THEN
				ROW_NUMBER() OVER (PARTITION BY COALESCE(isbot, 0) = 0 AND participation_rating IS NOT NULL
					ORDER BY participation_rating DESC, name COLLATE NOCASE, id) END AS rank
		FROM players WHERE ratingbase = 0 AND unrated = 0 AND ratedgames > 0
	)`

// RatingSearch selects and orders players for the ratings listing, which
// only includes rated players with at least one rated game.
type RatingSearch struct {
	Name string // exact, ignoring case
	ID   int
	// Q is part of a name, case-sensitive, or with % a LIKE pattern
	// ignoring case.
	Q string
	// Sort is a column from RatingSortColumns.
	Sort          string
	Desc          bool
	Limit, Offset int
}

var RatingSortColumns = map[string]bool{
	"id": true, "name": true, "rating": true, "ratedgames": true, "maxrating": true, "participation_rating": true, "isbot": true,
}

// filter returns the WHERE and ORDER BY clauses over ranked for q, and the
// WHERE clause's arguments.
func (q RatingSearch) filter() (where, orderBy string, args []any, err error) {
	if !RatingSortColumns[q.Sort] {
		return "", "", nil, fmt.Errorf("ratings: cannot sort by %q", q.Sort)
	}
	where = ` WHERE 1 = 1`
	if q.Name != "" {
		where += ` AND name = ? COLLATE NOCASE`
		args = append(args, q.Name)
	}
	if q.ID != 0 {
		where += ` AND id = ?`
		args = append(args, q.ID)
	}
	switch {
	case strings.Contains(q.Q, "%"):
		// As the games history matches players: a LIKE pattern ignoring
		// case, where only % is a wildcard ("_" is allowed in names).
		where += ` AND name LIKE ? ESCAPE '\'`
		args = append(args, strings.NewReplacer(`\`, `\\`, "_", `\_`).Replace(q.Q))
	case q.Q != "":
		where += ` AND instr(name, ?) > 0` // case-sensitive, no wildcards
		args = append(args, q.Q)
	}
	order := "ASC"
	if q.Desc {
		order = "DESC"
	}
	return where, ` ORDER BY ` + q.Sort + ` ` + order + `, name COLLATE NOCASE, id`, args, nil
}

// RatingPosition returns the 0-based position of the player with exactly
// this name (case-sensitive) in the listing q selects and orders, or
// ErrNotFound if q doesn't list them. Limit and Offset are ignored.
func (s *Store) RatingPosition(ctx context.Context, q RatingSearch, name string) (int, error) {
	where, orderBy, args, err := q.filter()
	if err != nil {
		return 0, err
	}
	var pos int
	err = s.db.QueryRowContext(ctx, rankedRatings+`, ordered AS (
		SELECT name, ROW_NUMBER() OVER (`+orderBy+`) - 1 AS pos FROM ranked`+where+`)
		SELECT pos FROM ordered WHERE name = ?`,
		append(args, name)...).Scan(&pos)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("ratings position of %s: %w", name, err)
	}
	return pos, nil
}

// Ratings returns one page of the ratings listing and its total size.
func (s *Store) Ratings(ctx context.Context, q RatingSearch) ([]RankedRating, int, error) {
	where, orderBy, args, err := q.filter()
	if err != nil {
		return nil, 0, err
	}
	var total int
	if err := s.db.QueryRowContext(ctx, rankedRatings+` SELECT count(*) FROM ranked`+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count ratings: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, rankedRatings+`
		SELECT name, rating, ratedgames, maxrating, participation_rating, isbot, rank FROM ranked`+where+orderBy+` LIMIT ? OFFSET ?`,
		append(args, q.Limit, q.Offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("list ratings: %w", err)
	}
	defer rows.Close()
	ratings := []RankedRating{}
	for rows.Next() {
		var r RankedRating
		if err := rows.Scan(&r.Name, &r.Rating, &r.RatedGames, &r.MaxRating, &r.Participation, &r.IsBot, &r.Rank); err != nil {
			return nil, 0, fmt.Errorf("list ratings: %w", err)
		}
		ratings = append(ratings, r)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list ratings: %w", err)
	}
	return ratings, total, nil
}

// RatingByName returns the rating of the player with exactly this name
// (case-sensitive), or ErrNotFound.
func (s *Store) RatingByName(ctx context.Context, name string) (PublicRating, error) {
	var r PublicRating
	err := s.db.QueryRowContext(ctx, selectPublicRating+` WHERE name = ?`, name).
		Scan(&r.Name, &r.Rating, &r.RatedGames, &r.MaxRating, &r.Participation, &r.IsBot)
	if errors.Is(err, sql.ErrNoRows) {
		return PublicRating{}, ErrNotFound
	}
	if err != nil {
		return PublicRating{}, fmt.Errorf("get rating for %s: %w", name, err)
	}
	return r, nil
}
