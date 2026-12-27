# Multi-session cleanup

The server runs single-session by default (`TAK_ALLOW_MULTIPLE_SESSIONS=false`):
a player has one connection, and a new login replaces it. This matches the
current playtak-ui. Multi-session comes with the JSON protocol, with one game
per session.

Code that exists only to keep single-session behaviour is marked with a
`// single-session:` comment. Once multi-session is fully deployed and the
setting is removed, delete each marked branch and the setting itself, so
legacy rules don't build up in the code.

Find them all with:

```sh
grep -rn "single-session:" internal cmd
```

## Marked checks

| Where | What it does in single-session mode |
| --- | --- |
| `internal/session/manager.go` `bind` | A new login sends "You've logged in from another window" to the old connection and disconnects it. |
| `internal/game/manager.go` `Accept` | Starting a game stops the players' text connections observing, because the text client shows a single board. |
| `internal/game/manager.go` `addObserver` | A player in a game can't observe another game on a text connection. |

Also remove `AllowMultipleSessions` from `session.Config`, `game.Config`,
`config.Config`, `.env.example` and `cmd/server/main.go`.

## Still player-level, to change for several games per player

Game events go to the connections attached to the game, not to every
connection of the player. Text connections are attached at the start and on
login; JSON ones when they start the game or send `game.attach`. A player is away when none of
their connections follows the game. What's left:

- A player is in at most one game (`Manager.byPlayer`), so a JSON player
  can't start a second game: `seek.accept` gets `GAMES_IN_PROGRESS`.
- Every text login replays the player's game in progress to the new
  session (`Session.resumeGame` in `internal/session/account.go`).

Keep this file up to date when adding a `// single-session:` marker.
