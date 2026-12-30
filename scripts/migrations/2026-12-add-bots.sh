#!/usr/bin/env bash
# Add the bots table: a bot's owner and its API key. players.isbot stays the
# role; a bots row holds only the owner and the key. Keys are stored as
# SHA-256 hashes; the raw key is never written.
#
# Requires 2026-09-players-id-primary-key.sh to have run first, since the
# foreign keys need players.id to be a primary key.
#
# Idempotent (safe to re-run).
set -eo pipefail

scriptpath=$(cd "$(dirname "$0")" && pwd)
playersdb="${1:-$scriptpath/../../playtakdb/players.db}"
[ -f "$playersdb" ] || { echo "players.db not found at $playersdb" >&2; exit 1; }

pk=$(sqlite3 "$playersdb" "SELECT pk FROM pragma_table_info('players') WHERE name = 'id';")
if [ "$pk" != "1" ]; then
	echo "players.id is not a primary key; run 2026-09-players-id-primary-key.sh first" >&2
	exit 1
fi

sqlite3 "$playersdb" <<'SQL'
.bail on
BEGIN IMMEDIATE;
CREATE TABLE IF NOT EXISTS bots (
	player_id        INTEGER PRIMARY KEY REFERENCES players (id) ON DELETE CASCADE,
	owner_id         INTEGER REFERENCES players (id) ON DELETE SET NULL,
	key_hash         BLOB UNIQUE,
	key_prefix       TEXT,
	key_created_at   INTEGER,
	key_last_used_at INTEGER
);
CREATE INDEX IF NOT EXISTS idx_bots_owner ON bots (owner_id);
COMMIT;
SQL
echo "bots is present"
