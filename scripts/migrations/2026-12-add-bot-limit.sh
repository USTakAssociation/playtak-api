#!/usr/bin/env bash
# Add players.bot_limit: how many bots a player may create for themselves.
# NULL or 1 is the default of one bot; moderators raise it for players who
# run several.
#
# Idempotent (safe to re-run).
set -eo pipefail

scriptpath=$(cd "$(dirname "$0")" && pwd)
playersdb="${1:-$scriptpath/../../playtakdb/players.db}"
[ -f "$playersdb" ] || { echo "players.db not found at $playersdb" >&2; exit 1; }

has=$(sqlite3 "$playersdb" "SELECT count(*) FROM pragma_table_info('players') WHERE name = 'bot_limit';")
if [ "$has" = "0" ]; then
	sqlite3 "$playersdb" "ALTER TABLE players ADD COLUMN bot_limit INTEGER DEFAULT 1;"
fi
echo "players.bot_limit is present"
