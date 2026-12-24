# PlayTak Tournaments (draft)

**Status: draft for community review.** Open questions are at the end.

Native tournaments on PlayTak: organizers set up a tournament, players start
their games from the tournament page, results come in automatically, and the
USTA board publishes the results on ustak.org. It replaces the 2023 draft
([playtak-api#7](https://github.com/USTakAssociation/playtak-api/pull/7)).

## Contents

1. [Overview](#1-overview)
2. [Formats](#2-formats)
3. [Data model](#3-data-model)
4. [Lifecycle](#4-lifecycle)
5. [Playing a game](#5-playing-a-game)
6. [Results](#6-results)
7. [Scheduling](#7-scheduling)
8. [Roles](#8-roles)
9. [API](#9-api)
10. [Export](#10-export)
11. [tak-server changes](#11-tak-server-changes)
12. [Planned](#12-planned)
13. [Open questions](#13-open-questions)

## 1. Overview

A separate **tournament service** runs tournaments. tak-server only plays
the games.

```
PlayTak UI ──REST──► tournament service ──PUT /v1/seeks──► tak-server
    │                     ▲                                       │
    └──────WebSocket──────┼───────────────────────────────────────┤
                          └──── webhook: game.started, game.ended ┘
```

| Tournament service | tak-server |
| --- | --- |
| Tournaments, players, stages, pairings | Seeks, games, clocks |
| Schedules and deadlines | Reconnects and abandons |
| Results, standings, tiebreaks | Storing games and ratings |
| HTML export, audit log | Accounts and tokens |

- It is a separate Go module in this repository, with its own SQLite
  database. Deploying it does not restart live games.
- It talks to tak-server only through REST and a webhook, so another game's
  server could use it later.
- **API first.** Everything the service does is in its public API. The
  PlayTak UI is one client. Nok's tournament kit could be merged with it or
  read from it, and the community can build their own clients.
- Tournament games are always rated, and they use tak-server's existing
  tournament rules: one game at a time, other seeks removed, 15 minutes to
  reconnect.
- Guests and bots cannot enter.
- Past tournaments are not imported. They stay on ustak.org as they are.

## 2. Formats

A tournament is one or more **stages** played in order, for example groups
and then a knockout.

| Format | Pairing |
| --- | --- |
| `round_robin` | Players are split into groups. Everyone in a group plays everyone else in it. Rounds are made with the circle method. |
| `single_elimination` | A seeded bracket (a knockout). The loser of a match is out. Top seeds get byes if the player count is not a power of 2. An optional match for third place is played by the two semifinal losers. The organizer can edit the bracket before the stage starts. |
| `nohat_swiss` | A fixed number of rounds. Each round pairs players with similar scores who have not met before. See [NoHat Swiss](#nohat-swiss). |

Common shapes today: round-robin groups and then a bracket, a bracket
alone, or NoHat Swiss alone.

**Ratings.** Each tournament picks its `rating_source`: `usta` (USTA
tournament rating, the default) or `playtak` (PlayTak rating). Seeds,
groups, NoHat Swiss first rounds and the rating cap all use it.

- `playtak` ratings come from tak-server's `GET /v1/ratings/{name}`.
- `usta` ratings come from the [USTA rating list](https://ustak.org/ratings/).
  That site is static HTML, so the service reads the JSON export it is built
  from (the `ratings.json` the tak_tournament script uses). The board
  publishes that file on ustak.org, and the service reads it from a
  configured URL. Until it is published, the organizer uploads the file.

**Groups** are made by ranking players by rating and spreading them evenly
across groups, so each group gets a similar mix. Group size has a minimum
and a maximum. The organizer can also make the groups by hand.

**Bracket seeding** is one of:

| `seeding` | How |
| --- | --- |
| `group` | From the group results in a fixed order, for example the winner of group 1 against the winner of group 3, and group 2 against group 4 |
| `rating` | 1 v N, 2 v N-1, and so on, by rating |
| `manual` | The organizer places every player |

### NoHat Swiss

A Swiss variant named after the community member NoHat. It is the format
used for open tournaments today, made by the
[tak_tournament](https://github.com/Jakur/tak_tournament) script. The
service does the same thing natively.

- The stage has a list of rounds, giving the number of **matches** each
  player plays in that round, for example `[2, 2, 2, 1]`.
  - **1 match:** normal pairing. With an odd number of players, one player
    gets a bye. A bye is worth a full match win. A player gets at most one
    bye in a stage.
  - **2 matches:** each player gets two different opponents in the round,
    as white first in one and black first in the other. There are no byes.
  - More than 2 matches is allowed, for example for a blitz event, but not
    used today: it made results less fair, so larger tournaments add a
    round instead.
- Each match is the stage's `games` games: usually 2, with colors swapped
  after the first. With 1 game per match (the 7s Open), pairing also
  balances colors, so each player's whites and blacks stay close.
- A round is paired only when every match of the round before has a
  result. Unplayed matches are scored by the organizer by the tournament's
  rules.
- Usual rounds by player count:

  | Players | Rounds |
  | --- | --- |
  | 11 or fewer | Round robin instead (use the `round_robin` format) |
  | 12 to 24 | `[2, 2, 2, 1]` |
  | 25 or more | `[2, 2, 2, 2, 1]`, with more 2-match rounds for larger events |

- Ties for a prize are broken by a double round robin among the tied
  players, using the stage's tiebreak settings (3+5 blitz in 2025),
  repeated as needed. The service adds it as an extra stage with only the
  tied players.
- **Score** is the player's points so far.
- **Pairing** finds the pairings with the smallest sum of
  `(score A − score B)²` over all pairings. These are never allowed:
  - a player against themselves
  - two players who met in an earlier round
  - the same two players twice in one round
- **First round:** everyone has the same score, so pairing spreads
  strength instead. Players are split into three thirds by rating, and
  each player should meet all three thirds, counting themselves.
- Pairing searches with simulated annealing, a random search, as the script
  does. The stage stores its `random_seed`, so the same inputs always give
  the same pairings.
- The organizer reviews the pairings, and can swap players, before
  publishing the round.
- Withdrawn and removed players are not paired again. Their finished games
  still count, for them and for their opponents.

### Matches

Two players meet in a **match** of `games` games (1 or more). Colors
alternate: player A is white in odd games, player B in even games.

- **Points** are a stage setting, for a game win, draw and loss. The
  default is 2, 1 and 0, so a 2-game match is worth 4. This is what the
  ustak.org pages and today's tools use. The organizer can pick 1, ½ and 0
  instead.
- **Knockout:** the player with more points after all games wins the match.
  The final can have a different number of games (`final_games`). If the
  match is tied, the service adds **tiebreak games** in pairs, with the
  stage's tiebreak settings (3+5 blitz today), until one player leads after
  a pair. The organizer can stop this and pick the winner.

### Standings

Players are ranked by points. By default, ties are **not broken**: tied
players share the place, shown as `2=`. A stage can turn on tiebreaks, in
order:

| Tiebreak | Meaning |
| --- | --- |
| `buchholz` | Sum of the scores of the player's opponents |
| `head_to_head` | Points in games between the tied players |
| `wins` | Number of games won |

Ties for a prize or a place that advances are settled by tiebreak games, or
by the organizer. The top `advance` players of each group go to the next
stage.

## 3. Data model

Names and values follow the JSON protocol's
[value conventions](json-protocol.md#value-conventions): field names are
lowercase with `_` between full words, times and durations are integer
Unix milliseconds, enum values are lowercase, and a missing value is left
out, never `null`.

`settings` is a game settings object with the fields of the JSON
protocol's [seek record](json-protocol.md#seek-record): `size`, `time`,
`increment`, `half_komi`, `pieces`, `capstones`, `opening`,
`increment_scales`, `extra_time_move`, `extra_time`. The service turns it
into the format of `PUT /v1/seeks` when it creates a seek. tak-server
checks it.

**tournament**

| Field | Type | Meaning |
| --- | --- | --- |
| `id` | integer | |
| `name` | string | For example `2026 Open` |
| `slug` | string | Path on ustak.org, for example `2026/open` |
| `status` | string | `draft`, `registration`, `running`, `finished`, `cancelled` |
| `settings` | settings | Default for every stage |
| `rating_source` | string | `usta` (default) or `playtak` |
| `registration_opens`, `registration_closes`, `starts_at`, `ends_at` | integer | Unix milliseconds |
| `info` | object | The information sheet, below |

`info` holds what today's information sheets say, so the service can show
it on PlayTak and in the export:

| Field | Meaning |
| --- | --- |
| `level` | For example `beginner`, `intermediate`, `open` |
| `description` | Short text |
| `rating_cap` | Highest rating allowed, from `rating_source`. Left out for none. |
| `members_only`, `us_only`, `past_winners_excluded` | Entry rules |
| `eligibility_notes` | Exceptions, in words |
| `preset` | Name of the PlayTak preset players used before native seeks |
| `matches_per_week` | Expected pace |
| `director`, `discord_channel` | Contacts |
| `prizes` | List of place, prize and note |
| `notes` | Anything else, in Markdown |

The organizer checks entry rules when accepting players. The service shows
a warning when a player is over `rating_cap`.

**organizer**: `tournament_id`, `username`

**participant**

| Field | Type | Meaning |
| --- | --- | --- |
| `tournament_id`, `username` | | |
| `display_name` | string | Name shown in the export, if not the username |
| `country` | string | Country code, for the flag on ustak.org |
| `rating` | integer | Rating from `rating_source` when the tournament starts |
| `seed` | integer | Set by the organizer, or from `rating` |
| `status` | string | `applied`, `accepted`, `withdrawn`, `removed` |

**stage**

| Field | Type | Meaning |
| --- | --- | --- |
| `id`, `tournament_id`, `order` | integer | |
| `name` | string | For example `Groups`, `Finals` |
| `format` | string | See [Formats](#2-formats) |
| `settings` | settings | Overrides the tournament's |
| `games` | integer | Games per match |
| `final_games` | integer | Knockout: games in the final. Defaults to `games`. |
| `points` | object | `win`, `draw`, `loss` for a game. Default 2, 1, 0. |
| `tiebreak_settings` | settings | For tiebreak games |
| `tiebreaks` | list of string | Standings tiebreaks, in order. Empty by default. |
| `group_size_min`, `group_size_max` | integer | Round robin |
| `advance` | integer | Players who go on from each group |
| `seeding` | string | Knockout: `group`, `rating` or `manual` |
| `third_place_match` | boolean | Knockout: play a match for third place. Default `false`. |
| `rounds` | list of integer | NoHat Swiss: matches per player in each round |
| `random_seed` | integer | NoHat Swiss: so pairings can be made again |
| `status` | string | `pending`, `running`, `finished` |

**group**: `id`, `stage_id`, `name`, and its members (`group_id`, `username`)

**round**

| Field | Type | Meaning |
| --- | --- | --- |
| `id`, `stage_id`, `number` | integer | In a bracket, 1 is the first level |
| `deadline` | integer | Unix milliseconds. Left out for none. |

**match**

| Field | Type | Meaning |
| --- | --- | --- |
| `id`, `stage_id`, `group_id`, `round_id` | integer | |
| `player_a`, `player_b` | string | In a bracket, empty until the earlier match ends. A bye has no `player_b` and no games. |
| `winner` | string | Knockout only |
| `ruling_a`, `ruling_b` | number | Points set by the organizer. They replace the points from the games. Left out if none. |
| `ruling_by`, `ruling_note` | string | Who made the ruling, and why |

**game**

| Field | Type | Meaning |
| --- | --- | --- |
| `id`, `match_id`, `number` | integer | |
| `tiebreak` | boolean | A knockout tiebreak game |
| `white`, `black` | string | Usernames |
| `status` | string | See below |
| `seek_id` | integer | The service's open seek for this game, if any. Used to find and cancel it. |
| `playtak_game_id` | integer | The PlayTak game that counts. Set when the game starts. |
| `result` | string | PTN result: `R-0`, `0-F`, `1-0`, `1/2-1/2`, ... |
| `reason` | string | tak-server's `reason` (`road`, `flats`, `time`, `abandon`, ...), or `forfeit` |
| `set_by` | string | Left out if played. The organizer's username if set by hand. |
| `scheduled_at` | integer | Agreed start time, Unix milliseconds. Left out if none. |

| Game status | Meaning |
| --- | --- |
| `pending` | Players not known yet |
| `open` | Can be played |
| `seeking` | A seek is open on tak-server |
| `playing` | The game is in progress |
| `finished` | Has a result, played or set by the organizer |
| `void` | Cancelled. Does not count. |

**playtak_game**: every PlayTak game the service has seen for a tournament,
so nothing is lost when a game is voided and replayed.

| Field | Type | Meaning |
| --- | --- | --- |
| `playtak_game_id` | integer | |
| `tournament_id`, `match_id` | integer | `match_id` is empty if the players have no match |
| `game_id` | integer | The tournament game it was matched to. Left out if unmatched. |
| `white`, `black`, `settings`, `result`, `reason` | | From the webhook |
| `status` | string | `counted`, `unmatched`, `ignored` (by the organizer), `replaced` (an earlier attempt, for example before a void) |

**schedule_proposal**: `id`, `game_id`, `proposed_by`, `times` (list),
`status` (`open`, `accepted`, `replaced`)

**audit_log**: `tournament_id`, `username`, `action`, `before`, `after`,
`time`

## 4. Lifecycle

1. **Draft.** An organizer creates the tournament and its stages.
2. **Registration.** Players apply. The organizer accepts or removes them,
   or adds players directly. No players can be added after the tournament
   starts: late entries would upset the pairings.
3. **Seeding.** The service reads each player's rating from the
   tournament's `rating_source`, then makes seeds and groups from it. The
   organizer can change them.
4. **Running.** Starting a stage makes its rounds, matches and games.
   For NoHat Swiss, it makes only the first round. The organizer pairs
   each next round when the round before is done. Players schedule and
   play.
5. **Next stage.** When every game in a stage is `finished` or `void`, the
   organizer checks the standings and starts the next stage, which is
   filled from the players who advance.
6. **Finished.** The organizer closes the tournament and exports it.

A `draft` tournament can be deleted. Once registration opens, it can only
be cancelled, and running, finished and cancelled tournaments are kept.

A player who withdraws, or is banned, keeps their finished games. The
organizer scores their unplayed matches by the tournament's rules.

When a game stops being playable (it is voided or forfeited, a player
withdraws, or the tournament is cancelled), the service cancels any open
seek for it on tak-server.

## 5. Playing a game

1. The player opens the tournament page and clicks **Play** on an `open`
   game.
2. The UI calls `POST /api/v1/games/{id}/play` on the tournament service.
3. The service checks the player is in the game, then:
   - **If the player's own seek for this game is still open**, it replies
     with that seek. It does not make a second one.
   - **If the opponent's seek for this game is still open** (checked with
     `GET /v1/seeks`), it replies with that seek's ID. The UI sends
     `seek.accept`, and the game starts.
   - **Otherwise** it calls tak-server `PUT /v1/seeks` with its service
     key: creator, opponent, color, settings, `tournament: true`, the
     tournament ID and the tournament game ID. It stores the returned seek
     ID in `seek_id` and sets the game to `seeking`.
4. The opponent accepts the seek, from the seek list or by clicking
   **Play**.
5. tak-server sends `game.started` with the new game ID and both
   tournament IDs. The service stores `playtak_game_id` and sets the game
   to `playing`.
6. tak-server sends `game.ended`. The service stores the result.

Notes:

- The player who clicks must be online. Otherwise tak-server answers
  `creator_not_online`.
- A seek is removed when its creator's last connection closes. **Play**
  makes a new one.
- The color always comes from the game, not from who clicks.
- The service handles **Play** for one game at a time. If both players
  click at once, the second click finds the first player's seek.
- tak-server's tournament rules still apply. For example, a player in
  another tournament game cannot get a new seek
  (`TOURNAMENT_IN_PROGRESS`). The service passes the error on to the UI.

## 6. Results

### Webhook

tak-server posts to the tournament service when a tournament game starts
and ends. Every game with `tournament: true` is sent, including games
from seeks that players made by hand.

```json
{"evt":"game.started","game":1043,"tournament_id":12,"tournament_game_id":88,"white":"alice","black":"bob","settings":{"size":6,"time":900000,"increment":15000,"half_komi":4,"...":"..."},"ts":1795370400000}
{"evt":"game.ended","game":1043,"tournament_id":12,"tournament_game_id":88,"white":"alice","black":"bob","settings":{"...":"..."},"result":"R-0","reason":"road","ts":1795372800000}
```

| Field | Type | Req. | Meaning |
| --- | --- | --- | --- |
| `evt` | string | yes | `game.started` or `game.ended` |
| `game` | integer | yes | PlayTak game ID |
| `tournament_id` | integer | no | From the seek. Left out for seeks with no tournament. |
| `tournament_game_id` | integer | no | From the seek. Only seeks the service creates have it. |
| `white`, `black` | string | yes | Usernames |
| `settings` | settings | yes | The game's settings |
| `result`, `reason` | string | `game.ended` only | As in the JSON protocol's `game.over` |
| `ts` | integer | yes | When it happened, Unix milliseconds |

- Both events carry the same fields, so the service can match a game from
  either one. Events can arrive late or out of order after retries.
- Each request is signed with HMAC-SHA256 of the body, using a shared
  secret, in an `X-Signature` header.
- tak-server retries with a growing delay for up to 24 hours, until it gets
  a `2xx`. Events waiting to be sent are stored, so they survive a
  tak-server restart. The service ignores an event it already has (same
  `game` and `evt`).

### Matching a game to a tournament game

The service matches each new PlayTak game with the first step that
applies:

1. **`tournament_game_id` is set** (seeks the service creates). That game,
   if its white and black are the event's players.
2. **`tournament_id` is set** (a client picked the tournament when making
   the seek by hand). An `open` or `seeking` game in that tournament with
   the same white, black and settings.
3. **Neither is set** (text clients and older JSON clients). The same
   search, across all running tournaments.

Settings are compared after filling in defaults, for example standard
pieces for the board size. If the pair has several such games, the lowest
game number wins. tak-server does not check either ID, so a game whose IDs
do not fit its players is treated as unmatched.

If no step finds exactly one game, the service does not guess. A
tournament game between two players who have a match, but with the wrong
colors or settings (for example the wrong time control), is listed under
that match as **unmatched**. The organizer can use it or ignore it.

### When the webhook is not enough

| Case | What happens |
| --- | --- |
| A game could not be matched, for example wrong colors or settings | The organizer links the PlayTak game ID. The service reads the result from `GET /v1/games-history/{id}`. |
| The service was down for more than 24 hours | Same: the organizer links the game, or the service re-reads `playing` games from the history API at startup |
| tak-server restarted during the game | The game has no result. The organizer voids it and reopens the game for a replay. |

### Organizer changes

The organizer can override anything:

- forfeit a game (`result` `1-0` or `0-1`, `reason` `forfeit`)
- void a game, or reopen it for a replay
- ignore a matched PlayTak game, or use another one instead (an unmatched
  game, or any game by ID)
- replace a game's or a match's outcome with their own ruling

Missed deadlines, no-shows and games that should not count (for example a
resign on move 1) are always the organizer's call. The service counts every
matched game. Every change is written to the audit log.

## 7. Scheduling

Optional. Players can click **Play** at any time.

- A player proposes one or more times. The opponent accepts one, or
  proposes other times.
- Times are stored in UTC and shown in each viewer's time zone.
- Times must be before the round's deadline, if it has one.
- The UI can copy the agreed time as a Discord timestamp (`<t:1795370400:F>`)
  to post on Discord.
- Organizers see every agreed time and can set one.

## 8. Roles

Players log in to the tournament service with their PlayTak access token.
Tokens are random strings stored as hashes, so the service cannot check one
itself. It calls a new tak-server endpoint, `GET /v1/auth/me`, and keeps
the answer for a minute.

| Role | Who | Can |
| --- | --- | --- |
| Anyone | | Read tournaments, standings and exports |
| Player | Logged in | Apply, withdraw, play and schedule their games |
| Organizer | Listed for the tournament | Everything for that tournament, including adding other organizers |
| Tournament director | PlayTak role `td`, set by an admin with `admin.set_role` | Create tournaments. The creator becomes the first organizer. |
| Admin | PlayTak role `admin` | Everything |

An admin sets the `td` role once per person, not once per tournament.

## 9. API

Bodies are JSON with the names and values described in
[Data model](#3-data-model). Every request sends an `X-Client-Name` header,
as for tak-server. Logged-in requests send `Authorization: Bearer <PlayTak
access token>`.

| Method and path | Who | Does |
| --- | --- | --- |
| `GET /api/v1/tournaments` | anyone | List tournaments |
| `GET /api/v1/tournaments/{id}` | anyone | Tournament, stages, groups, matches, games and standings. Organizers also get unmatched PlayTak games. |
| `POST /api/v1/tournaments` | td | Create |
| `PATCH /api/v1/tournaments/{id}` | organizer | Edit, change status |
| `DELETE /api/v1/tournaments/{id}` | organizer | Delete a `draft` tournament. Any other status gets `WRONG_STATUS`. |
| `PUT`, `DELETE /api/v1/tournaments/{id}/organizers/{name}` | organizer | Add or remove an organizer |
| `POST /api/v1/tournaments/{id}/participants` | player, organizer | Apply, or add a player |
| `PATCH /api/v1/tournaments/{id}/participants/{name}` | organizer, or the player to withdraw | Accept, remove, seed, withdraw |
| `PUT /api/v1/tournaments/{id}/ratings` | organizer | Upload the USTA `ratings.json`, or read it again from the configured URL |
| `POST /api/v1/tournaments/{id}/stages` | organizer | Add a stage |
| `PATCH /api/v1/stages/{id}` | organizer | Edit a stage, its groups or its bracket before it starts |
| `POST /api/v1/stages/{id}/start` | organizer | Make rounds, matches and games |
| `GET /api/v1/me/tournaments` | player | My running tournaments, for a client's tournament picker when making a seek by hand |
| `GET /api/v1/me/games` | player | My open games in every tournament |
| `POST /api/v1/games/{id}/play` | player in the game | See [Playing a game](#5-playing-a-game). Returns `{"seek":499,"accept":false}`, or `"accept":true` if the UI should accept the opponent's seek. |
| `POST /api/v1/games/{id}/schedule` | player in the game, organizer | Propose or accept times |
| `PATCH /api/v1/games/{id}` | organizer | Forfeit, void, reopen, link a game, set a result |
| `PATCH /api/v1/matches/{id}` | organizer | Set or clear a ruling |
| `PATCH /api/v1/playtak-games/{id}` | organizer | Use or ignore a PlayTak game |
| `GET /api/v1/tournaments/{id}/audit` | organizer | Audit log |
| `POST /api/v1/stages/{id}/rounds` | organizer | NoHat Swiss: pair the next round, as a draft |
| `PATCH /api/v1/rounds/{id}` | organizer | Edit draft pairings, publish the round |
| `GET /api/v1/tournaments/{id}/export?format=` | anyone | `html`, `json` or `csv`. See [Export](#10-export). |
| `GET /embed/tournaments/{id}` | anyone | Live results page for an iframe. See [Embed](#embed). |
| `POST /api/v1/webhooks/tak-server` | tak-server (signed) | Game events |

Errors have the same fields as the JSON protocol's
[`error`](json-protocol.md#10-errors) event, with an HTTP status:

```json
{"code":"WRONG_STATUS","message":"This game has already finished"}
```

| Status | `code` | Meaning |
| --- | --- | --- |
| `400` | `INVALID_FIELD` | A field is missing or wrong. See `field`. |
| `401` | `AUTH_FAILED` | Missing, expired or revoked access token |
| `403` | `PERMISSION_DENIED` | You may not do this |
| `404` | `NOT_FOUND` | No such tournament, stage, game or player |
| `409` | `WRONG_STATUS` | Not allowed in the current status, for example **Play** on a finished game |
| `502` | `GAME_SERVER_ERROR` | tak-server refused the seek. `game_server_code` has its error, such as `creator_not_online`. |

## 10. Export

`GET /api/v1/tournaments/{id}/export?format=html|json|csv`. Anyone can
export, at any time. A running tournament exports its results so far.

| Format | Contents |
| --- | --- |
| `json` | The whole tournament: stages, groups, rounds, matches, games, standings. The same shape as `GET /api/v1/tournaments/{id}`. |
| `csv` | One row per game: stage, group or round, match, game number, white, black, result, reason, PlayTak game ID, date. |
| `html` | A zip of the tournament's folder for ustak.org (`{slug}/`). The board uploads it as it is. |

### HTML pages

The pages follow what Nok's tournament kit builds for ustak.org today:

- Static HTML with one stylesheet. Every page works without JavaScript. A
  small script only refreshes players' current USTA ratings from
  `/ratings/rating_all.html` on ustak.org.
- `index.html`: name, settings line (for example `6x6 · 15 min + 10 s ·
  komi 2 · groups then playoffs`), status and winner, players by seed,
  then each stage.
- `info/index.html`: the information sheet, from `info`.
- Places show ties as `2=`. Each result links to
  `https://www.playtak.com/games/{id}/ninjaviewer`. Player names link to
  their ratings page and show their country flag.
- Results show as on today's pages: `R`, `F`, `1`, `0`, `½`. Forfeits show
  as `+` and `-`.

Each stage adds pages for its format:

| Format | Pages |
| --- | --- |
| `round_robin` | On `index.html`: each group's standings (place, player, played, points). `group{n}/index.html`: the group's standings and every match. |
| `single_elimination` | On `index.html` (or `finals.html`): the bracket, one column per level. Each match shows both players, each game's result and the match score. Tiebreak games are listed under the match. |
| `nohat_swiss` | Standings (place, player, score) after the latest round, and each round's pairings and results. |

Each round-robin group and each NoHat Swiss stage also gets a `t.json` in
the [tak_tournament](https://github.com/Jakur/tak_tournament) script's
format, as today, so existing pages and tools that read it keep working.

### Embed

Instead of uploading files, the board can embed live results with an
iframe. The service serves the same pages as the HTML export, always up to
date:

```html
<iframe src="https://playtak.com/embed/tournaments/12" style="width:100%;height:80vh;border:0"></iframe>
```

| Path | Shows |
| --- | --- |
| `/embed/tournaments/{id}` | The whole tournament, as `index.html` |
| `/embed/tournaments/{id}/stages/{stage_id}` | One stage |
| `/embed/tournaments/{id}/players/{name}` | One player's pairings and results |

- No login. The pages allow framing from any site.
- Pages are cached for one minute.
- Text from organizers and players (names, notes, prizes) is escaped.
  Markdown in `notes` is turned into plain HTML with no scripts or raw
  HTML.
- Ratings show as they were at the start of the tournament. The live
  USTA rating script is only in the HTML export, which runs on ustak.org.
- Links inside the iframe stay in the iframe. Game links open the game
  viewer in a new tab.

## 11. tak-server changes

| Change | Why |
| --- | --- |
| Webhook for tournament games: `game.started` and `game.ended`, as in [Webhook](#webhook). Signed, stored until sent, and retried. Settings: `TAK_TOURNAMENT_WEBHOOK_URL`, `TAK_TOURNAMENT_WEBHOOK_SECRET`. | Results without polling |
| `PUT` and `GET /v1/seeks`: rename `pntId` to `tournamentId`, and add an optional `tournamentGameId`. `tournamentGameId` without `tournamentId` is refused with `400`. These keep the camelCase of tak-server's REST API. | The service tags the seeks it creates |
| Carry both IDs from the seek to the game. Store `tournament_id` in the games table, with an index. `tournament_game_id` stays in memory and in the webhook queue only. | Results survive restarts. History can be read by tournament. |
| `GET /v1/games-history?tournament_id=`, and `tournament_id` in game records | Tools such as Nok's kit find a tournament's games without guessing. It lists games from seeks tagged with the tournament. The service's export is still what counts. |
| JSON protocol: optional `tournament_id` on `seek.create` (it implies `tournament: true`), and in seek and game records. JSON protocol version 1.1. | Clients can offer a tournament picker |
| `GET /v1/auth/me` (Bearer): `{"name":"alice","roles":["td"]}` | The service checks PlayTak tokens |
| `td` role, set with `admin.set_role`. Add it to the roles in the JSON protocol (`session.welcome`, `admin.set_role`). | Who can create tournaments |
| `DELETE /v1/seeks/{id}` with the service key | The service cancels seeks for games that can no longer be played |
| No rate limit on `GET /v1/seeks` with the service key | The service checks for open seeks on every **Play** |
| `PUT /v1/seeks` refuses `tournament: true` seeks for guests and bots (`422 tournament_not_allowed`), as `seek.create` and `seek.accept` do | Same entry rules as the service |

Clients no longer need the tournament checkbox when creating a seek. The
tournament service creates tournament seeks. A client that keeps a manual
seek dialog can offer a tournament picker instead, filled from
`GET /api/v1/me/tournaments`. Seeks made by hand with no tournament still
work: they are matched by players.

## 12. Planned

- **Notifications** (to be worked out in full). Tell players when a round
  is paired, when their opponent proposes a time, and when a deadline is
  close. Two simple channels:
  - a **Discord webhook** for each tournament, posting pairings and results
    to its channel
  - **email** as a backup, to the address on the player's PlayTak account
- **Team events**, such as Trans-AtlanTAK
- **Mentor-Mentee options** for NoHat Swiss, from the tak_tournament
  script: McMahon bonus points (some players start with extra points) and
  teams (players on the same team are never paired)
- **Double elimination**
- **Other games** on the same tournament service

## 13. Open questions

1. **Anything missing?** Tell us what your tournament needs that is not
   here.
