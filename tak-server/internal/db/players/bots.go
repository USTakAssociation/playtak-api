package players

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// APIKey is a bot's key, from the bots table. Only the prefix is kept in a
// readable form.
type APIKey struct {
	Prefix     string
	CreatedAt  time.Time
	LastUsedAt time.Time // zero until first use
}

// OwnedBot is a bot listed for its owner.
type OwnedBot struct {
	Name   string
	HasKey bool
}

// Key returns the bot's API key, or ErrNotFound if it has none.
func (s *TokenStore) Key(ctx context.Context, botID int) (APIKey, error) {
	var k APIKey
	var created int64
	var used sql.NullInt64
	err := s.db.QueryRowContext(ctx,
		`SELECT key_prefix, key_created_at, key_last_used_at FROM bots WHERE player_id = ? AND key_hash IS NOT NULL`,
		botID).Scan(&k.Prefix, &created, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return APIKey{}, ErrNotFound
	}
	if err != nil {
		return APIKey{}, fmt.Errorf("get api key: %w", err)
	}
	k.CreatedAt = time.Unix(created, 0)
	if used.Valid {
		k.LastUsedAt = time.Unix(used.Int64, 0)
	}
	return k, nil
}

// Owner returns the ID of the bot's owner, or 0 if it has none.
func (s *TokenStore) Owner(ctx context.Context, botID int) (int, error) {
	var owner sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT owner_id FROM bots WHERE player_id = ?`, botID).Scan(&owner)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("get bot owner: %w", err)
	}
	return int(owner.Int64), nil
}

// OwnedBy lists the bots ownerID owns that still have the bot role, by name.
func (s *TokenStore) OwnedBy(ctx context.Context, ownerID int) ([]OwnedBot, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT p.name, b.key_hash IS NOT NULL FROM bots b JOIN players p ON p.id = b.player_id
		 WHERE b.owner_id = ? AND p.isbot = 1 ORDER BY p.name`, ownerID)
	if err != nil {
		return nil, fmt.Errorf("list owned bots: %w", err)
	}
	defer rows.Close()
	out := []OwnedBot{}
	for rows.Next() {
		var b OwnedBot
		if err := rows.Scan(&b.Name, &b.HasKey); err != nil {
			return nil, fmt.Errorf("list owned bots: %w", err)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// SetOwner sets the bot's owner, creating its row if needed.
func (s *TokenStore) SetOwner(ctx context.Context, botID, ownerID int) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO bots (player_id, owner_id) VALUES (?, ?)
		 ON CONFLICT (player_id) DO UPDATE SET owner_id = excluded.owner_id`, botID, ownerID)
	if err != nil {
		return fmt.Errorf("set bot owner: %w", err)
	}
	return nil
}

// SetKey stores the bot's key hash, replacing any key it had in the same
// write, so the old key stops working at once.
func (s *TokenStore) SetKey(ctx context.Context, botID int, hash []byte, prefix string, created time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO bots (player_id, key_hash, key_prefix, key_created_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT (player_id) DO UPDATE SET key_hash = excluded.key_hash, key_prefix = excluded.key_prefix,
		 key_created_at = excluded.key_created_at, key_last_used_at = NULL`,
		botID, hash, prefix, created.Unix())
	if err != nil {
		return fmt.Errorf("set api key: %w", err)
	}
	return nil
}

// ClearKey removes the bot's key and reports whether it had one. The owner
// is kept.
func (s *TokenStore) ClearKey(ctx context.Context, botID int) (bool, error) {
	result, err := s.db.ExecContext(ctx,
		`UPDATE bots SET key_hash = NULL, key_prefix = NULL, key_created_at = NULL, key_last_used_at = NULL
		 WHERE player_id = ? AND key_hash IS NOT NULL`, botID)
	if err != nil {
		return false, fmt.Errorf("clear api key: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("clear api key: %w", err)
	}
	return n > 0, nil
}

// ByKeyHash returns the ID of the bot whose key hashes to hash.
func (s *TokenStore) ByKeyHash(ctx context.Context, hash []byte) (int, error) {
	var id int
	err := s.db.QueryRowContext(ctx, `SELECT player_id FROM bots WHERE key_hash = ?`, hash).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("find api key: %w", err)
	}
	return id, nil
}

// TouchKey records that the bot's key was used at t.
func (s *TokenStore) TouchKey(ctx context.Context, botID int, t time.Time) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE bots SET key_last_used_at = ? WHERE player_id = ?`, t.Unix(), botID); err != nil {
		return fmt.Errorf("touch api key: %w", err)
	}
	return nil
}
