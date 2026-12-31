# tak-server

The PlayTak game server, rewritten in Go. It replaces the Java server in
`../server`.

**Status:** phase 2 of the migration. It speaks the Java server's text
protocol over telnet and WebSocket, so the current playtak-ui, bots and the
compatibility suite in `../tests` work unchanged, apart from the deliberate
changes listed under
[Changes from the Java server](#changes-from-the-java-server). It also
speaks the [JSON protocol](docs/json-protocol.md) on the same ports.
Multiple sessions per player and async games come later.

## Contents

- [How it fits together](#how-it-fits-together)
- [Repository layout](#repository-layout)
- [Packages](#packages)
- [Running locally](#running-locally)
- [Configuration](#configuration)
- [Testing](#testing)
- [HTTP API](#http-api)
- [Rate limits](#rate-limits)
- [Database migrations](#database-migrations)
- [Deploying](#deploying)
- [Changes from the Java server](#changes-from-the-java-server)

## How it fits together

```
 telnet :10000 ──┐
                 ├─ transport ─ session ─┬─ auth ─────────── db/players
 websocket :9999 ┘   (lines)   (one per  ├─ seek
                               connection)├─ online
                                         ├─ game ── tak      db/games
                                         ├─ chat
 http :9998 ──── api ─ auth, seek        └─ moderation
```

- **transport** reads and writes lines on a connection. Each connection has
  a reader goroutine, a writer goroutine and a send queue, so a slow client
  never blocks anyone else.
- **session** turns each line into a typed command, calls the service that
  handles it, and renders the resulting events in the client's protocol
  version. The text format lives in `protocol/legacy` and the JSON format
  in `protocol/jsonproto`; `protocol/router` picks one per connection.
- **game** runs one goroutine per live game. That goroutine owns the
  board, the clocks and the timers; sessions send it a command and wait
  for the reply, up to `TAK_GAME_COMMAND_TIMEOUT`. Timers (running out of
  time, reconnect windows) post work to the same goroutine, so a game's
  state never needs a lock.
- **tak** is the rules engine. It's pure (no I/O and no clocks) and has been
  checked move for move against the Java engine.
- **online** holds the players who are logged in, and guests. Registered
  players are loaded from the database when they log in; nobody else is
  held in memory.
- **Finished games** are written to a pending-results file first, then
  saved to the games DB in the background, with retries. A busy database
  or a restart can't lose a result.

## Repository layout

```
tak-server/
├── cmd/server/     entry point (main.go)
├── internal/       all server code, one package per area (see Packages)
├── deploy/         deploy.sh and rollback.sh, run on the server by GitHub Actions
├── docs/           json-protocol.md, multi-session-cleanup.md, go-migration-plan.md, oauth-design.md (draft)
├── .env.example    every setting, with defaults
└── README.md
```

Related code outside this folder:

| Path | What it is |
| --- | --- |
| `../scripts/migrations/` | Database migrations, run by `deploy.sh` |
| `../scripts/development/` | `create_databases.sh` and `add_user.sh` for local setup |
| `../tests/` | End-to-end suites run against a live server: `suite/` (text protocol) and `jsonsuite/` (JSON protocol) |
| `../.github/workflows/tak-server-*.yml` | CI and deploys |

Inside a package, files are split by area. The two largest:

| Package | Files |
| --- | --- |
| `internal/game` | `game.go` (the game goroutine, moves, resign, timeouts), `actions.go` (undo, draw, give time), `observe.go`, `reconnect.go` (disconnects and rejoining), `clock.go`, `manager.go` (starting games, the game list, results) |
| `internal/session` | `session.go` (connection lifecycle and command dispatch), `account.go` (login, registration, passwords), `game.go`, `seek.go`, `chat.go`, `sudo.go`, `manager.go` (all connections, logins, presence) |

## Packages

| Package | What it does |
| --- | --- |
| `cmd/server` | Entry point. Loads config, opens the databases and wires everything together. |
| `internal/config` | Settings from environment variables, with an optional `.env` file. |
| `internal/transport` | The connection interface the session layer uses. `telnet` and `websocket` implement it. |
| `internal/session` | One `Session` per connection: login, command dispatch, cleanup. `Manager` tracks every connection. |
| `internal/protocol` | Typed commands and events, independent of the wire format. |
| `internal/protocol/legacy` | The text protocol: parsing lines into commands and formatting events per protocol version (0–4). |
| `internal/protocol/jsonproto` | The JSON protocol ([docs/json-protocol.md](docs/json-protocol.md)): parsing commands and formatting events. |
| `internal/protocol/router` | Holds each connection's codec, switches telnet to JSON on `Protocol json`, and holds back a JSON connection's events until a command's reply is sent. |
| `internal/auth` | Login, registration, password resets and REST tokens. Passwords use bcrypt. |
| `internal/online` | Who is online: the registry of logged-in players and guests. |
| `internal/seek` | Open seeks and rematches. |
| `internal/game` | Live games: the game goroutine, clocks, undo/draw/give time, observers, disconnects, and saving results. |
| `internal/tak` | The rules of Tak: placing, moving, roads, flat wins, TPS. |
| `internal/chat` | Shout, rooms and Tell, and keeping gagged players' messages to themselves. |
| `internal/moderation` | `sudo` commands for moderators and admins. |
| `internal/api` | The HTTP REST API. |
| `internal/clientip` | Finds the client's real IP behind a reverse proxy, trusting proxy headers only from configured proxies. |
| `internal/ratelimit` | Per-key token buckets (per IP, per username), built on `golang.org/x/time/rate`. |
| `internal/email` | Sends mail over SMTP, or logs it when no SMTP server is set. |
| `internal/db` | Opens SQLite. `players` and `games` hold the queries, and `dbtest` creates throwaway databases for tests. |

## Running locally

You need Go (the version in `go.mod`) and `sqlite3` for the setup scripts.

1. **Create the databases.** From the repo root:

   ```sh
   bash scripts/development/create_databases.sh
   ```

   This creates `playtakdb/players.db` and `playtakdb/games.db` and applies
   every migration.

2. **Add some accounts.** Every account gets the password `password`:

   ```sh
   bash scripts/development/add_user.sh testuser1 playtakdb/players.db
   bash scripts/development/add_user.sh testuser2 playtakdb/players.db
   ```

   For an admin, add a user, then set the flag:

   ```sh
   bash scripts/development/add_user.sh adminuser playtakdb/players.db
   sqlite3 playtakdb/players.db "UPDATE players SET is_admin = 1 WHERE name = 'adminuser'"
   ```

3. **Configure.** In `tak-server/`:

   ```sh
   cp .env.example .env
   ```

   Then point the databases at the files you just created:

   ```sh
   TAK_PLAYERS_DB=../playtakdb/players.db
   TAK_GAMES_DB=../playtakdb/games.db
   ```

4. **Run it:**

   ```sh
   cd tak-server
   go run ./cmd/server
   ```

   Or build a binary:

   ```sh
   go build -o tak-server ./cmd/server
   ./tak-server
   ```

5. **Try it.** Connect with telnet and log in as a guest:

   ```sh
   nc localhost 10000
   Login Guest
   ```

   Or point playtak-ui at `ws://localhost:9999`.

The server stops cleanly on Ctrl-C (`shutdown`) or SIGTERM (`restart`,
which tells JSON clients when to reconnect), closing connections with a
proper close frame. SIGUSR1 drains: no new games start, and players are
told the server restarts once the games in progress end; `/health` reports
it. SIGUSR2 ends a drain. Any game result not yet saved to the database stays in
the pending-results file and is saved on the next start.

## Configuration

Everything is set with environment variables. A `.env` file in the working
directory is loaded first, and variables already set in the environment
override it. [`.env.example`](.env.example) documents every variable. The
main ones:

| Variable | Default | Purpose |
| --- | --- | --- |
| `TAK_TELNET_ADDR`, `TAK_WS_ADDR`, `TAK_HTTP_ADDR` | `:10000`, `:9999`, `:9998` | Listen addresses. |
| `TAK_PLAYERS_DB`, `TAK_GAMES_DB` | `/playtakdb/...` | SQLite database files. |
| `TAK_RECONNECT_TIMEOUT` | `2m` | How long a disconnected player's game is held open. |
| `TAK_TOURNAMENT_RECONNECT_TIMEOUT` | `15m` | The same, for tournament games. |
| `TAK_GAME_COMMAND_TIMEOUT` | `10s` | How long a command waits for its game before failing with NOK. |
| `TAK_PENDING_RESULTS_FILE` | beside the games DB | Where finished games wait until they're saved. |
| `TAK_ALLOW_MULTIPLE_SESSIONS` | `false` | Let a player stay logged in on several connections. See [docs/multi-session-cleanup.md](docs/multi-session-cleanup.md). |
| `TAK_SMTP_*` | empty | Outgoing email. Empty means emails are logged instead; their bodies only at `debug` level, since they can hold passwords. |
| `TAK_SERVICE_API_KEY` | empty | Shared secret for service-to-service calls such as `PUT /v1/seeks`. Empty disables them. |
| `TAK_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. |
| `TAK_TRUSTED_PROXIES` | `127.0.0.1/32,::1/128` | Reverse proxies whose `X-Real-IP` / `X-Forwarded-For` headers are believed. See [Rate limits](#rate-limits). |
| `TAK_MAX_CONNECTIONS_PER_IP` | `100` | Open telnet and WebSocket connections allowed per client IP (an IPv6 /64 counts as one). Over it, telnet connections are closed and WebSocket upgrades get `429`. `0` turns it off. |
| `TAK_CONNECTION_LIMIT_EXEMPT` | (empty) | IPs or CIDRs, comma-separated, with no connection cap, e.g. a host running many bots. |
| `TAK_LOGIN_LIMIT` | `username` | `username` counts failed logins per username as well as per IP; `ip` limits per IP only. |
| `TAK_EVENTS_CSV_URL` | the USTA events sheet | The events Google Sheet, published to the web as CSV. Fetched at most every 30 minutes. |
| `TAK_PUBLIC_GAMES_DB` | empty | The downloadable copy of the games DB, reported by `GET /v1/games-history/db`. Empty makes that endpoint 404. |
| `TAK_RATING_CURSOR_FILE` | `previous.txt` beside the games DB | The rating job's cursor: the last game ID it has finished with. Same format as the NestJS job's `previous.txt`. |
| `TAK_RATING_LIST_FILE` | empty | Where the rating job writes the gzipped list the ratings page loads (`ratinglist.json.gz`). Empty skips it. |

`TAK_EVENT_SUBSCRIBER_URL` is read, but the game update webhooks it
configures aren't implemented yet.

## Testing

### Unit tests

```sh
cd tak-server
go test -race ./...
```

The tests cover the unhappy paths as well as the happy ones. Tests use throwaway SQLite databases (`internal/db/dbtest`), and the
game tests replace the clock and timers with fakes, so nothing sleeps. The
rules engine in `internal/tak` has 100% coverage.

### Comparing the rules engine with Java

This test plays random games through both the Go and Java engines and
checks that they agree after every move. It needs a JDK and the
built Java server:

```sh
(cd ../server && mvn package)
go test -tags javadiff ./internal/tak/ -run JavaDiff -v
```

`TAK_DIFF_GAMES` sets the number of games (default 500). `TAK_DIFF_SEED`
replays a failure; the seed is printed on every run.

### Compatibility suite

`../tests` holds the integration tests that run over the wire against a live
server, Java or Go. With the server running against a database that has
`testuser1`–`testuser3` and an admin account:

```sh
cd ../tests
TAK_ADMIN_USER=adminuser TAK_ADMIN_PASS=password go test -p 1 ./... -v -timeout 600s
```

That runs `suite/` (text protocol) and `jsonsuite/` (JSON protocol, over
WebSocket and telnet) one after the other.

Without the admin variables, the admin tests are skipped. See
[../tests/README.md](../tests/README.md) for more options. Tests that check
old Java behaviour the Go server deliberately changed are commented out
with a note, next to their Go versions.

## HTTP API

| Method and path | Purpose |
| --- | --- |
| `POST /v1/auth/login` | Log in with name and password; returns an access token (1 hour) and a refresh token (30 days). |
| `POST /v1/auth/register` | Register; the password is emailed. |
| `POST /v1/auth/refresh` | Swap a refresh token for a new pair. The old one stops working. |
| `POST /v1/auth/guest` | Get a guest name and token. |
| `POST /v1/auth/logout` | Revoke tokens. |
| `GET /v1/seeks` | List open seeks. |
| `PUT /v1/seeks` | Create a seek (service key required). |
| `/v1/auth/reset/*`, `/v1/auth/password`, `/v1/bots/*`, `/v1/admin/*` | Password reset and change, bot accounts and API keys, and moderation. See [docs/json-protocol.md](docs/json-protocol.md), section 13. |
| `GET /v1/games-history` | Games history, filtered and paginated. Player names match exactly, ignoring case; `%` in a name matches any run of characters (`Aaa%`, `%bot`). |
| `GET /v1/games-history/{id}` | One game. |
| `GET /v1/games-history/ptn/{id}` | One game as PTN (text). |
| `GET /v1/games-history/db` | Size and modification time of the downloadable games DB. |
| `GET /v1/ratings` | Rated players, paginated. |
| `GET /v1/ratings/{name}` | One player's rating (exact name). |
| `GET /events` | USTA events, from the events sheet. |
| `GET /health` | Liveness check. |

The public read-only paths (`/v1/seeks`, `/v1/games-history`,
`/v1/ratings`, `/events`, `/health`) are the ones the NestJS API served on
api.playtak.com, so their clients don't change. Every endpoint sends
`Access-Control-Allow-Origin: *`, so browser clients can call the API
directly.

There is no OpenAPI spec; the sections below are the reference.

### Conventions

- Request and response bodies are JSON (`Content-Type: application/json`),
  except the PTN endpoint, which returns plain text. Request bodies are
  capped at 64 KB.
- Errors are `{"error": "<code>"}` with a matching status. Every endpoint can
  also return `500 {"error":"internal_error"}`, and the rate-limited ones
  `429 {"error":"rate_limited"}` with a `Retry-After` header in seconds (see
  [Rate limits](#rate-limits)). A body that isn't valid JSON gets
  `400 {"error":"invalid_json"}`.
- Timestamps in token responses are RFC 3339. The public endpoints send
  JavaScript-style ISO times (`2026-01-02T15:04:05.000Z`) and dates in game
  rows as milliseconds since the epoch, as the NestJS API did.
- Authenticated calls send `Authorization: Bearer <token>`.
- Every call except the games history, ratings, `/events` and `/health`
  must send an `X-Client-Name` header, such as `MyClient/1.0` (up to 64 letters, digits, `.`, `_`, `-`
  and `/`). Without it the call gets `400 client_name_required`. That
  includes `PUT /v1/seeks`, so the tournament service must send it.

### Auth

Tokens are stored only as SHA-256 hashes in the `auth_tokens` table.
Expired ones are purged hourly. Changing or resetting a password revokes all
of a player's tokens, and admins can revoke them with `sudo revoke <name>`
or `POST /v1/admin/users/{name}/revoke`. Access tokens log in to the JSON
protocol (see [docs/json-protocol.md](docs/json-protocol.md)) and
authorize the Bearer endpoints: logout, password change, bots and admin.

**`POST /v1/auth/login`**

```json
{"username": "alice", "password": "secret"}
```

`200`:

```json
{
  "name": "Alice",
  "accessToken": "...",
  "accessTokenExpiresAt": "2026-01-02T16:04:05Z",
  "refreshToken": "...",
  "refreshTokenExpiresAt": "2026-02-01T15:04:05Z"
}
```

`name` is the name as registered, which may differ in case from what was
sent. Access tokens last 1 hour, refresh tokens 30 days. A wrong password,
unknown name and banned account all get `401 invalid_credentials`.

**`POST /v1/auth/register`**

```json
{"username": "alice", "email": "alice@example.com"}
```

`201 {"name": "alice"}`. The password is emailed. Errors: `400`
`invalid_username` (4–16 letters, digits or `_`, starting with a letter),
`invalid_email`, `guest_name` (names containing "guest"); `409 name_taken`.

**`POST /v1/auth/refresh`**

```json
{"refreshToken": "..."}
```

`200` with the same body as login. The old refresh token stops working.
An unknown, expired or already-used token gets `401 invalid_token`.

**`POST /v1/auth/guest`**

No body. `200 {"name": "Guest123", "guestToken": "<20 lowercase letters>"}`.
Log in over telnet or WebSocket with `Login Guest <guestToken>`, or with
`guest_token` in the JSON `session.login`, to get that guest name. The same
token rejoins that guest until it has been offline for 8 hours. The reply
also has `guestTokenExpiresAt`.

**`POST /v1/auth/logout`**

Revokes the bearer access token and, if a body is sent, the refresh token
in it:

```json
{"refreshToken": "..."}
```

`204`, also for unknown or already-revoked tokens.

### Seeks

A seek is a game offer waiting for an opponent. Seeks use the Java server's
field names, so the tournament service only needs the new path
(`/v1/seeks`, formerly `/api/v1/seeks`):

```json
{
  "id": 12,
  "pntId": null,
  "creator": "alice",
  "opponent": null,
  "timeContingent": 600,
  "timeIncrement": 30,
  "extraTimeTriggerMove": 0,
  "extraTimeAmount": 0,
  "incrementScales": false,
  "opening": "swap",
  "komi": 2,
  "boardSize": 6,
  "capstones": 1,
  "pieces": 30,
  "unrated": false,
  "tournament": false,
  "color": "ANY"
}
```

Times are in seconds. `komi` is in flats (halves allowed). `opening` is
`swap` or `double black stack`. `color` is the creator's color: `WHITE`,
`BLACK` or `ANY`. `opponent` limits who can accept; `pntId` is the
tournament service's own ID for the game, returned as sent.

**`GET /v1/seeks`** returns every open seek as a JSON array.

**`PUT /v1/seeks`** posts a seek for a player who is online, for
services like tournament scheduling. It needs
`Authorization: Bearer <TAK_SERVICE_API_KEY>`. The body is a seek as above;
`id` is ignored, and `opponent`, `pntId`, `opening` and `color` can be left
out. It goes to the creator's newest connection that can display it. On a
text connection it replaces that connection's seek; a JSON connection
keeps its other seeks. The seek gets the creator's current rating. `200`
returns the seek as created. Errors: `401 invalid_service_key`,
`400 invalid_color`, `400 invalid_opponent` (the creator themself),
`404 creator_not_online`, `422 incompatible_protocol`
(none of the creator's connections can display the seek, e.g. an old
client and a `double black stack` opening), `422 tournament_not_allowed`
(a tournament seek with a guest or a bot as creator or opponent).

### Games history

**`GET /v1/games-history`** returns a page of games:

```json
{"items": [ ... ], "total": 1234, "page": 1, "perPage": 50, "totalPages": 25}
```

Each item is a full games row:

| Field | Notes |
| --- | --- |
| `id` | |
| `date` | Start time, milliseconds since the epoch |
| `size` | Board size |
| `player_white`, `player_black` | |
| `notation` | Moves, comma-separated, in the server's move format |
| `result` | `R-0`, `0-R`, `F-0`, `0-F`, `1-0`, `0-1`, `1/2-1/2`, or `0-0` while in progress |
| `timertime`, `timerinc` | Seconds |
| `rating_white`, `rating_black` | Ratings when the game was played |
| `rating_change_white`, `rating_change_black` | Set by the rating job |
| `unrated`, `tournament`, `increment_scales` | 0 or 1 |
| `komi` | In half flats (`4` is 2 flats) |
| `pieces`, `capstones` | `-1` means the standard count for the size |
| `extra_time_amount`, `extra_time_trigger` | Seconds, and the move it's added at |
| `opening` | `swap` or `double black stack` |

Query parameters, all optional:

| Parameter | Meaning |
| --- | --- |
| `limit` | Page size, default 50, at most 1000 |
| `page` | Page number, counting from 0 (the response's `page` counts from 1) |
| `skip` | Rows to skip; used only when `page` is 0 or missing |
| `sort` | Any field above; default `id` |
| `order` | `desc` (default) or `asc` |
| `id`, `date` | `5`, a range `5-10` (inclusive, either order), a list `5,7,9` (up to 100), `>5` or `<5`. `date` is in milliseconds |
| `player_white`, `player_black` | Exact name, ignoring case. `%` matches any run of characters (`Aaa%`, `%bot`) |
| `game_result` | A result above, or `X-0` / `0-X` for any white / black win |
| `mirror` | `true` also matches games with the colors swapped: the players and `game_result` are matched from the other side |
| `type` | `normal` (rated, not tournament), `tournament` or `unrated` |
| `size`, `timertime`, `timerinc`, `komi`, `extra_time_amount`, `extra_time_trigger`, `increment_scales` | Exact match on that field |

Errors: `400 invalid_sort` (unknown `sort` or `order`), `400 invalid_filter`
(a malformed number, range or `type`, or a player name longer than 22
characters, room for a 20-character name in `%...%`).

**`GET /v1/games-history/{id}`** returns one game row. `400 invalid_id`,
`404 not_found`.

**`GET /v1/games-history/ptn/{id}`** returns the game as PTN (Portable Tak
Notation), as `text/plain`. Same errors as above.

**`GET /v1/games-history/db`** describes the downloadable games database:
`{"size": 123456789, "mtime": "2026-01-02T03:04:05.000Z", "mtimeMs": 1767323045000}`.
`404 not_found` if `TAK_PUBLIC_GAMES_DB` isn't set.

### Ratings

**`GET /v1/ratings`** returns a page of players who have played at least one
rated game, in the same page shape as the games history:

```json
{
  "name": "alice",
  "rating": 1650.2,
  "ratedgames": 312,
  "maxrating": 1702.5,
  "participation_rating": 1640,
  "isbot": false,
  "rank": 12
}
```

`participation_rating` is `null` for players it hasn't been computed for.
`rank` is the player's place in the standings: by `participation_rating`
(highest first), then name, numbered 1, 2, 3… with no shared ranks. Bots and
players without a `participation_rating` get `null` and don't use up a rank.
Ranks are counted over the whole list, so `sort`, `order`, `q`, `name` and
the page don't change them.

Query parameters, all optional:

| Parameter | Meaning |
| --- | --- |
| `limit`, `page`, `skip`, `order` | As for the games history |
| `sort` | Any field above except `rank`, or `id`; default `participation_rating`. Ties are broken by name, so the order is the same on every request |
| `name` | Exact name, ignoring case |
| `id` | Player id |
| `q` | Part of a name, case-sensitive (`q=bcr` finds `bcreature`, not `BCreature`). Surrounding spaces are ignored. With `%`, it is a whole-name pattern that ignores case, as in the games history's player filters (`bcr%`, `%bot`, `%cre%`); `_` always matches itself |
| `around` | Exact name, case-sensitive. Returns the page that holds this player in the list the other parameters select and order, ignoring `page` and `skip`; the response's `page` says which page that is |

Errors: `400 invalid_sort`, `400 invalid_filter` (non-numeric `id`, or `q`
longer than 22 characters, room for a 20-character name in `%...%`), `404 not_found` (`around` names a player who
isn't in the list: unknown, filtered out, unrated, without rated games, or a
linked account).

**`GET /v1/ratings/{name}`** returns one player in the shape above, without
`rank`. The name matches exactly, case included. `404 not_found`.

### Events and health

**`GET /events`** returns the USTA events from the events sheet:

```json
{
  "data": [
    {
      "name": "Winter Open",
      "event": "Tournament",
      "category": "Open",
      "start_date": "2026-01-10",
      "end_date": null,
      "details": "https://...",
      "registration": null,
      "standings": null
    }
  ],
  "categories": ["All", "Open"]
}
```

Dates are passed through from the sheet as text. Link fields are `null`
unless they're `http://` or `https://` URLs. The sheet is cached for 30
minutes and refreshed in the background, and the response has
`Cache-Control: max-age=300`. If the sheet can't be fetched and nothing is
cached, `502 events_unavailable`.

**`GET /health`** returns `{"status": "ok", "timestamp": "..."}`. It isn't
rate limited.

### Rating job

`tak-server rate` rates the games played since its last run and exits; run
it from cron (the NestJS job ran hourly). It updates the games and players
databases in one transaction, then the cursor file and the ratings page
list. It matches the NestJS job's results; see
[docs/phase2-api-design.md](docs/phase2-api-design.md). Never run it and the
NestJS job against the same databases: each would rate the same games.

## Rate limits

Logins, registrations and password resets are limited inside
`auth.Service`, so the same limits apply over REST, telnet and WebSocket:

| What | Limit |
| --- | --- |
| Failed logins per username from one IP (unless `TAK_LOGIN_LIMIT=ip`) | 10 per 15 minutes; a successful login resets it |
| Failed logins per username from all IPs (unless `TAK_LOGIN_LIMIT=ip`) | 100 per hour; a successful login resets it. An IP that name has logged in from in the last 30 days skips this limit (the one above still applies), so failures spread over many IPs can't lock the owner out. Remembered in memory only |
| Failed logins per IP | 20 per minute; successful logins don't count, so many players behind one IP can all log in. Logins still being checked count, so parallel attempts can't get past either login limit |
| Registrations per IP | 5 per hour, counting bot creation and refused attempts |
| Password reset emails per username | 3 sent per hour; requests with an unknown name or the wrong email don't count |
| Password reset requests per IP | 10 per hour, sent or not |
| `POST /v1/auth/refresh`, `/logout`, `/guest`, `/reset/confirm`, `/password`, and the `/v1/bots` (except `POST /v1/bots`) and `/v1/admin` endpoints, per IP | 30 per minute, shared |
| `GET /v1/seeks` per IP | 60 per minute |
| `GET /v1/games-history/*` and `/v1/ratings/*` per IP | 60 per minute, shared |
| `GET /events` per IP | 30 per minute |
| Chat messages per player (shouts, room shouts and tells together) | 10 per 10 seconds; over it the client gets `Error:You are sending messages too fast` |

A limited REST request gets `429 Too Many Requests` with a `Retry-After`
header and `{"error":"rate_limited"}`. Over the text protocol, a limited
login gets the usual `Authentication failure`, and registration and reset
requests get a `Registration Error:` or `Reset Token Error:` saying to try
later, so existing clients need no changes. Every refusal is logged at warn
level. Counters are kept in memory and reset on restart.

"Per IP" means per IPv4 address, or per IPv6 /64, since one machine or home
network usually gets a whole /64. Each limit tracks up to 100,000 keys
(about 12 MB). If a flood of addresses or names fills one, keys it already
tracks stay limited, but new ones are let through uncounted until old entries
expire (a minute for failed logins), rather than locking out every new user.
The hourly cleanup logs a warning with how many went uncounted.

**Client IPs behind nginx.** The server only sees the address that
connected to it, which behind nginx is nginx itself. nginx must pass the
real address in `X-Real-IP` (see [Deploying](#deploying)), and the server
believes that header only on connections from `TAK_TRUSTED_PROXIES`. A
client connecting directly, for example to port 9999, can't fake its IP by
sending the header. Telnet doesn't go through nginx, so it always sees real
addresses. Without the header, everyone behind nginx shares one per-IP
limit; the per-username limit still protects accounts.

## Database migrations

Schema changes are dated shell scripts in `../scripts/migrations`. They're
safe to run more than once.

- **Deploys run them automatically.** `deploy/deploy.sh` backs up both
  databases and runs every migration before starting the server, so there's
  nothing to run by hand. See [Deploying](#deploying).
- **Local development:** `create_databases.sh` creates fresh databases and
  runs every migration.
- **Adding a migration:** add the script, then add it to the end of
  `../scripts/migrations/run-all.sh`, the one list both `deploy.sh` and
  `create_databases.sh` run.

At startup the server checks that the players database has had the
migrations it relies on (the `id` primary key and the `auth_tokens` table)
and refuses to start if not, naming the script to run. That only matters if
the server is started without `deploy.sh`.

## Deploying

Production runs the binary under systemd on the VPS, next to the Java
server it replaces. GitHub Actions builds and deploys it:

| Workflow | Runs on | Does |
| --- | --- | --- |
| `tak-server-ci.yml` | pull requests to `dev` or `main` | `go vet`, govulncheck, `go test -race`, checks the deploy scripts, runs both end-to-end suites |
| `tak-server-cd-dev.yml` | push to `dev` (or run by hand) | tests, builds, deploys to beta |
| `tak-server-cd-prod.yml` | push to `main` (or run by hand) | tests, builds, deploys to prod |

The deploy job copies a release (binary, `.env`, migrations and the scripts
in `deploy/`) to the server and runs `deploy/deploy.sh beta|prod` as root.

### What deploy.sh does

Safe to run again. Before changing anything it checks that pm2 runs as
`ubuntu`, that `.env` sets the database paths and all three ports, and that
every nginx location proxying to `upstream playtak-api-<env>` sets
`X-Real-IP`. On an upgrade (the Go unit is already enabled), it keeps the
installed binary and `.env` as `tak-server.prev` and `.env.prev`, and
drains the running server: no new games start, and it waits for the games
in progress to end. It waits up to `TAK_DRAIN_WAIT` seconds (read from the
environment `deploy.sh` runs in, not `.env`; 7200, so 2 hours, by default). If games are
still running then, it ends the drain and aborts the deploy with nothing
changed. Then it:

1. Stops the Go and Java servers and the NestJS API (pm2 app
   `playtak-api-<env>`, stopped and saved so a reboot doesn't restart it).
   If any is still running afterwards, it stops there.
2. Backs up both databases to `/var/backups/tak-server-<env>/<time>/`. The
   backup is taken after stopping, so nothing can be written between the
   backup and the migrations. The rating cursor is saved with it.
3. Runs every migration. Each is safe to run more than once.
4. Installs the binary and `.env` to `/var/apps/tak-server-<env>/`, the
   unit `tak-server-<env>.service` (run as `ubuntu`, who owns the
   databases), and the rating job `tak-server-rate-<env>.service` with its
   timer, hourly at minute 19. On the first deploy it copies the NestJS
   rating cursor (`/var/apps/playtak-api-<env>/previous.txt`) to the Go one.
5. Disables the Java unit (`takserver-<env>.service`), so a reboot can't
   start both, and checks it really is disabled. Then it starts the Go unit
   and the rating timer.
6. Checks, within 30 seconds, that the server sends `Welcome!` on its
   telnet port, answers `GET /health` on its HTTP port and accepts a
   WebSocket upgrade on its WebSocket port. Then it points the nginx `upstream playtak-api-<env>` block (in
   `/etc/nginx/sites-enabled/proxysettings` for prod, `proxysettings-beta`
   for beta, serving api.playtak.com or api.beta.playtak.com) at the Go HTTP port, checks it with `nginx -t` and
   reloads. The NestJS port it replaces is saved for `rollback.sh`.
7. Deletes old backups, keeping the 10 newest. This runs only after a
   successful deploy, so failed deploys can't push out the last good backup.

If any step after stopping fails, it rolls back and fails the job. On the
first deploy it goes back to Java and NestJS; on an upgrade, to the previous
Go build (`rollback.sh --previous`):

| Failed during | Rollback |
| --- | --- |
| the backup | Start what ran before. The databases were not touched. |
| migrations or install | Restore the backup, then start what ran before. Nothing ran since the backup, so no data is lost, and a half-applied migration is undone. |
| starting or the health check | Start what ran before and keep the data. Go may have saved games, and Java (or the previous Go build) runs on the migrated databases. |

If the rollback itself fails, neither server is running. The job log then
shows `ROLLBACK FAILED` with the command to retry it by hand (the release
directory is kept after a failure), and the script exits with code 2
instead of 1.

Games in progress when the server stops end without a result, as with the
Java server. Warn players first with `sudo broadcast Message ...`.

### Rolling back

On the server, as root:

```sh
bash /var/apps/tak-server-prod/rollback.sh prod              # back to Java, keep the data
bash /var/apps/tak-server-prod/rollback.sh prod --restore-db # also restore the newest backup
bash /var/apps/tak-server-prod/rollback.sh prod --previous   # back to the previous Go build
```

`--previous` swaps `tak-server.prev` and `.env.prev` back in, starts Go and
the rating timer again and waits for `/health`. NestJS stays stopped and
the rating cursor stays with Go (or comes from the backup, with
`--restore-db`). Each deploy replaces `.prev` with the build it upgrades
from, so it only goes back one build.

Rolling back to Java stops the rating timer (waiting for a run in progress), moves
the Go rating cursor back to NestJS so it doesn't rate those games again,
starts Java and the NestJS API, and points nginx back at NestJS.

The Java server runs on the migrated databases, so restoring is rarely
needed. Restoring loses everything since the backup; the replaced files are
kept as `*.before-restore`, and the cursor saved with the backup is given
to NestJS. `rollback.sh` refuses to restore while Java is still running. It
restores with `sqlite3 .restore` rather than copying files, because the
databases are in WAL mode and the NestJS API may still have them open.

### Settings: the TAK_ENV secret

Each GitHub environment (`Beta`, `Prod`) needs a `TAK_ENV` secret holding
the whole `.env` file. It replaces the Java `PROPERTIES` secret. Set the
ports and database paths explicitly, because beta and prod share the
machine; `deploy.sh` refuses to run without `TAK_PLAYERS_DB`,
`TAK_GAMES_DB`, `TAK_TELNET_ADDR`, `TAK_WS_ADDR` and `TAK_HTTP_ADDR`. Beta, matching its Java config:

```sh
TAK_TELNET_ADDR=:10002
TAK_WS_ADDR=:10001
TAK_HTTP_ADDR=:10003
TAK_PLAYERS_DB=/var/apps/playtak-server-beta/players.db
TAK_GAMES_DB=/var/apps/playtak-server-beta/games.db
TAK_RECONNECT_TIMEOUT=4m
TAK_SMTP_HOST=mail.lunanode.net
TAK_SMTP_USER=admin@playtak.com
TAK_SMTP_PASSWORD=...
TAK_SMTP_FROM=admin@playtak.com
```

Prod uses ports `10000`, `9999` and `9998` and its own database paths.
See [`.env.example`](.env.example) for every setting.

### Before the first deploy

- `sqlite3` must be installed on the server; the migrations and backups use it.
- nginx: add `proxy_set_header X-Real-IP $remote_addr;` to every location
  that proxies to the server: `/ws` on playtak.com and beta.playtak.com,
  and `/api/` on beta.playtak.com. nginx connects from 127.0.0.1, which the
  default `TAK_TRUSTED_PROXIES` trusts.
- Announce the changes listed below, including asking anyone who can't log
  in to reset their password.

## Changes from the Java server

The deliberate changes in client-visible behaviour, for release notes:

**Games**
- With no moves played, `RequestUndo` replies `NOK` alone, not `NOK` then `OK`.
- `GiveTime` before the clock starts replies `NOK` and `Error:The clock has not started`. After a give, the player must wait 15 seconds before giving again; until then they get `Message You can give time again in N seconds` and `NOK`.
- A move that arrives after the mover's time has run out is refused, and the game ends on time. Java played the move, then ended the game.
- A bot playing black wins if white doesn't move within the starting time or 5 minutes, whichever is shorter. Java always waited 5 minutes.
- A disconnect notice gives the smaller of the reconnect window and the player's remaining clock, if it's their turn.
- On reconnect, the opponent's pending draw offer or undo request is sent again.
- Players can't observe their own game. In single-session mode they can't observe while playing.

**Chat**
- `Tell` only reaches online players. Anyone else, including unknown names, gets `Error:Player is not online`. Names match ignoring case.
- `ShoutRoom` requires having joined the room first, otherwise it replies `Error:You are not in that room`.
- Message length counts characters, so an emoji counts as one, not two.
- The IRC bridge is gone.
- No profanity filter: chat isn't masked and usernames aren't checked for bad words. Moderators handle abuse with gag, kick and ban. `sudo reload wordconfig` now replies `Command not found`.

**Moderation**
- Ranks are enforced: a moderator acts only on players, an admin on players and moderators, and nobody acts on themselves. Java let a moderator act on an admin who wasn't also flagged mod.
- Banning someone offline replies `<name> banned`. A ban also revokes the player's REST tokens and ends their game right away as a loss. Guests can only be kicked.
- `sudo set password` hides the password in the echo and the logs, and revokes the player's tokens (as do password resets and changes).
- `sudo list` output is sorted, without a trailing comma, and lists each player once.
- `mod`, `admin` and `bot` say when the player already has, or doesn't have, that role.
- `mod`, `admin` and `bot` (and their `un` forms) can't target an admin, including yourself; Java let any admin demote any other. Removing an admin takes a database change.
- New: `sudo revoke <name>` (admin only).

**Connections**
- WebSocket connections end with a close code that says why. Java just closed the socket.

  | Code | When |
  | --- | --- |
  | 1000 normal | the client quit |
  | 1001 going away | nothing received for 60 seconds (Java also dropped these, without a code), or the server is shutting down |
  | 1008 policy violation | logged in from another window, kicked or banned |
  | 1011 internal error | a line over 64 KB, or a client too slow to keep up |

- A client that falls 1024 lines behind is disconnected, so one slow connection can't hold up the server. Java kept queuing. Telnet clients are disconnected the same way, without a code.
- Each IP may hold `TAK_MAX_CONNECTIONS_PER_IP` (default 100) connections open at once. Java had no cap.
- Chat is limited to 10 messages per 10 seconds per player. Java had no limit.
- A connection can be in at most 50 chat rooms; joining more answers `Error:You are in too many rooms`. Java had no limit.

**Accounts**
- Java accepted some non-ASCII passwords through a legacy fallback. That fallback is gone, so those players need to reset their password.
- Logins, registrations and password resets are rate limited (see [Rate limits](#rate-limits)). Java had no limits.
- `SendResetToken` answers `Reset Token Error: Username or email address is invalid` for both an unknown name and a wrong email (Java said which), and `ResetPassword` with an unknown name answers `Wrong token`, so neither reveals which names are registered. Logins with an unknown name take as long as a wrong password.
