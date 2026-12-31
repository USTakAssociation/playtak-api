# PlayTak sign-in for other apps (OAuth2) (draft)

**Status: draft for review with PTN Ninja.** Open questions are at the end.

## Goal

PlayTak becomes an OAuth2 sign-in provider, as Discord is. Other apps can then
let a player sign in with their PlayTak account, and watch, chat and play on
PlayTak for them. The player types their PlayTak password only on playtak.com.
The app never sees it.

The first app is PTN Ninja. The same flow must also work for apps with no
backend: litak, uptak and variantak (web apps) and attak (a web app and a
desktop app).

This design does not cover:

- Signing in to PlayTak with another account (Google, Discord). PlayTak gives
  accounts; it does not take them.
- OpenID Connect (ID tokens, signing keys). An app gets the player's identity
  from `GET /v1/me`. We can add OIDC later if an app needs it.
- The text protocol. It is frozen and keeps its password login. There is no
  date to retire it: bot maintainers update slowly, and we cannot confirm when
  nobody uses it.

## Words used

| Word | Meaning here |
| --- | --- |
| Authorization server | PlayTak. It shows the sign-in page and gives tokens. |
| Client | An app that wants to act for a player, such as PTN Ninja. |
| Confidential client | A client with a backend that can keep a secret. PTN Ninja's Cloud Functions are one. |
| Public client | A client with no backend: a web page or a native app. It cannot keep a secret, because anyone can read its code. |
| PKCE | A check that ties the code to the app that asked for it. The app makes a random value, sends a hash of it first, and sends the value itself when it collects the tokens. A stolen code is then useless. |
| Scope | A permission the player gives the app, such as "chat". |
| Redirect URL | Where PlayTak sends the player back after sign-in. It must match a registered URL exactly. |

## How it works today

A player signs in with `POST /v1/auth/login` and their username and password.
The server returns an access token (1 hour) and a refresh token. A client opens
the JSON protocol WebSocket and sends `session.init` with the access token.
After that it can watch games, chat and play.

- `POST /v1/auth/guest` gives a guest token with no account. A guest can watch
  and chat now, from any site.
- Every REST endpoint sends `Access-Control-Allow-Origin: *`. The WebSocket
  accepts any origin.
- A token can do everything its player can do, including change the password
  and create bots.

No app calls the REST login from a browser today: every app uses the text
protocol. But an app could ask for a PlayTak password and call the login
endpoint itself. We do not want that. The app would see the password, the token could do
everything, and the player could not disconnect just that one app.

## Flow for an app with a backend (PTN Ninja)

This is the same flow PTN Ninja uses for Discord sign-in. PlayTak takes
Discord's place. PTN Ninja's Cloud Function is a confidential client: it holds
the client secret and the player's refresh token.

```mermaid
sequenceDiagram
    participant B as Player's browser
    participant P as PlayTak
    participant F as PTN Ninja function
    B->>P: Go to /oauth/authorize (PKCE hash)
    Note over P: Sign in, then Allow
    P->>B: Back to redirect URL with code
    B->>F: Code and PKCE value
    F->>P: POST /oauth/token with secret
    P->>F: Access and refresh tokens
    F->>P: GET /v1/me
    P->>F: Player id and username
    Note over F: Save link and refresh token
    F->>B: Connected
    Note over B,F: Each time the player plays
    B->>F: Ask for an access token
    F->>P: Refresh, save the new pair
    F->>B: Access token, 1 hour
    B->>P: WebSocket session.init
```

The password goes only to PlayTak. The secret and the refresh token stay in the
function.

**Connect the account (once):**

1. The player clicks Connect PlayTak in PTN Ninja.
2. The browser makes a random `state` and a PKCE value. It sends the player to
   `https://api.playtak.com/oauth/authorize` with `client_id`, `redirect_uri`,
   `scope`, `state`, `code_challenge` and `code_challenge_method=S256`.
3. PlayTak shows its sign-in page, then "PTN Ninja wants to: watch games, chat,
   play". The player signs in and clicks Allow.
4. PlayTak sends the player back to the redirect URL, for example
   `https://ptn.ninja/auth/playtak?code=…&state=…`. The code works once, for 1
   minute.
5. The browser checks `state`. It calls a callable Cloud Function with the code
   and the PKCE value.
6. The function calls `POST /oauth/token` with the code, the PKCE value,
   `client_id`, `client_secret` and `redirect_uri`. PlayTak returns an access
   token and a refresh token.
7. The function calls `GET /v1/me` with the access token. PlayTak returns the
   player's id and username.
8. The function writes a server-only document `playtakLinks/{playtakId}` with
   the PTN Ninja uid, the username and the refresh token. It puts `playtakId`
   and `playtakName` in the account's custom claims.

**Play (each time):**

1. The browser asks a Cloud Function for a PlayTak access token.
2. The function calls `POST /oauth/token` with `grant_type=refresh_token`. It
   saves the new refresh token in the same Firestore transaction, because the
   old one stops working. It returns only the access token (1 hour) to the
   browser.
3. The browser opens the WebSocket and sends `session.init` with the access
   token. It watches, chats and plays as the player.

The browser never holds the client secret or the refresh token.

## Flow for an app with no backend (litak, attak, uptak, variantak)

litak, uptak and variantak are web apps. attak is a web app and a desktop app,
so it registers both kinds of redirect URL.

A public client uses the same steps, with three changes. It has no client
secret. PKCE is required. It calls `POST /oauth/token` itself.

**A web app:**

- Its redirect URL is a page on its own site, for example
  `https://example-app.net/auth/playtak`.
- The page calls `POST /oauth/token` from the browser. PlayTak allows CORS on
  that endpoint only for the registered origins of public web apps.
- Keep the access token in memory. If the app keeps the refresh token in
  browser storage, a script on its page can steal it. So PlayTak treats each
  refresh token as single-use and watches for reuse (see
  [Tokens and disconnecting](#tokens-and-disconnecting)).

**A native app (desktop or phone, such as the attak desktop app):**

- Open the sign-in page in the system browser, never in a web view inside the
  app. In a web view, the app could read the password.
- Use one of these redirect URLs:
  - A loopback address, `http://127.0.0.1:{port}/callback`. The app listens on
    any free port. PlayTak matches everything except the port.
  - A link the app claims with the operating system, such as an https link on
    its own domain, or a custom scheme like `attak://auth`.
- Another app can claim the same custom scheme and catch the code. PKCE stops
  it from using the code.

A public client cannot prove who it is. Anyone can copy its `client_id`. The
redirect URL is the real protection: PlayTak sends the code only to a
registered URL.

## Registering an app

Only registered apps can use the flow. A PlayTak admin adds each app by hand.
An unknown `client_id`, or a redirect URL that is not an exact match, gets an
error page and no code.

| Field | Example | Notes |
| --- | --- | --- |
| `client_id` | `ptn-ninja` | Public. It goes in URLs. |
| Name | PTN Ninja | Shown on the consent page. |
| Type | confidential or public | Confidential apps get a secret. |
| Client secret | shown once | Stored as a hash, like bot API keys. Confidential apps only. |
| Redirect URLs | `https://ptn.ninja/auth/playtak` | Exact match. Loopback URLs match on everything except the port. |
| Web origins | `https://example-app.net` | Public web apps only. These get CORS on `/oauth/token`. |
| Scopes allowed | observe, chat, play | The most this app can ask for. Only an admin can allow `moderate` or `admin`. |
| Disabled | false | Turns the app off. All its tokens stop working. |

What registration can do:

- Keep a list of the apps players can connect, and show their real names on the
  consent page.
- Turn off one app, and close all its connections, without touching other apps.
- Limit what each app can ask for.

What it cannot do: stop someone from copying a public app's `client_id` into
their own app. A copy cannot receive codes at the real app's redirect URL, so
this is safe for web apps. For native apps with a custom scheme, PKCE is the
protection.

## Scopes

An app token can do only what its scopes allow. A command outside them gets
`PERMISSION_DENIED`. Tokens from playtak.com's own login have no scopes and work
as now.

| Scope | Allows | Who can get it |
| --- | --- | --- |
| `observe` | Sign in to the WebSocket, `GET /v1/me`, see the seek and game lists, watch games, join chat rooms and read them | Any registered app |
| `chat` | Send chat messages and open private rooms (`chat.send`, `chat.open`) | Any registered app |
| `play` | Create, accept and cancel seeks, rematch, move, offer draws and undos, resign | Any registered app |
| `moderate` | The moderator commands and endpoints: gag, kick, ban, unban, list | Apps an admin approves, such as litak |
| `admin` | The admin commands and endpoints: roles, broadcast, revoke, set password, bot limits and owners | Apps an admin approves, such as litak |

`moderate` and `admin` never give a player more rights than they have. A token
with `moderate` works only while its player is a moderator or admin. If the
player loses the role, the scope stops working. The consent page lists these
two scopes on their own lines, so the player sees what they allow.

An app token can never, with any scope:

- Change or reset its own player's password.
- Create bots, or make or read bot API keys.

Watching and chatting as a guest needs no scope and no sign-in. That works today
with `POST /v1/auth/guest`.

## Tokens and disconnecting

App tokens are the tokens PlayTak gives today, with the app and its scopes
added. An access token lasts 1 hour. A refresh token lasts 30 days, for every
kind of app: PlayTak holds no sensitive data.

- **Refresh tokens are single-use.** Each refresh returns a new pair, and the
  old refresh token stops working. This is how refresh works today.
- **Reuse ends the grant.** New: if an old refresh token is sent again, someone
  copied it. PlayTak then ends every token that app has for that player. The
  player must connect the app again.
- **Disconnecting.** The player can disconnect an app. PlayTak ends that app's
  tokens and closes its WebSocket connections with close reason `revoked`.
  Other apps and playtak.com stay signed in.
- **Bans and password resets.** A ban or a password reset ends app tokens too,
  as it ends other tokens today.
- **Disabling an app.** An admin can turn off an app. All its tokens stop
  working at once.

An app must handle `revoked`: show "PlayTak was disconnected" and offer to
connect again.

## CORS

The password endpoints will accept browser calls only from PlayTak's own sites.
Other sites then cannot ask for a PlayTak password and send it from the
browser. They must use the OAuth flow. No app calls these endpoints from a
browser today, so the change breaks nothing.

| Endpoints | Browser calls allowed from |
| --- | --- |
| `POST /v1/auth/login`, `/register`, `/refresh`, `/logout`, `/reset/*`, `/password` | PlayTak sites only: playtak.com, beta.playtak.com, and localhost for development |
| `/v1/bots/*` | PlayTak sites only |
| `/v1/admin/*` | PlayTak sites, and the web origins of apps allowed `moderate` or `admin` |
| `POST /oauth/token` | Registered origins of public web apps only. Confidential apps call it from their server, which needs no CORS. |
| `GET /oauth/authorize` | Not needed. It is a page the player goes to, not an API call. |
| `POST /v1/auth/guest`, `GET /v1/me`, `GET /v1/seeks`, games history, ratings, `/events`, `/health` | Any site, as now |
| JSON protocol WebSocket | Any site, as now. The token decides what the connection can do. |

CORS only limits scripts in a browser. It does not stop scripts on a server, or
password guessing. The login rate limits handle those. PlayTak uses no cookies,
so CORS is not needed against cross-site request forgery.

## Work list

**PlayTak server:**

- [ ] Restrict CORS on the password, bot and admin endpoints. This can ship
  first, on its own.
- [ ] Add the apps table, and an admin command to add, change and disable an
  app.
- [ ] Add `client_id` and `scopes` to `auth_tokens`.
- [ ] Add `GET /oauth/authorize`: the sign-in and consent page, with login rate
  limits.
- [ ] Add `POST /oauth/token`: codes (single-use, 1 minute, stored as hashes,
  PKCE checked) and refresh.
- [ ] End the grant when an old refresh token is used again.
- [ ] Add `GET /v1/me`.
- [ ] Check scopes on REST endpoints and on every JSON protocol command,
  including the player's role for `moderate` and `admin`.
- [ ] Let a player list and disconnect their apps.
- [ ] Add `/.well-known/oauth-authorization-server`, so apps can find the
  endpoints.
- [ ] Document all of it in the JSON protocol spec (v1.1).

**PTN Ninja:**

- [ ] Register PTN Ninja: redirect URLs for production and the emulator, and
  the scopes it needs.
- [ ] Add Connect PlayTak, the `/auth/playtak` page, and the link function (the
  Discord sign-in function is the model).
- [ ] Add the function that returns a fresh access token.
- [ ] Use the JSON protocol WebSocket to watch, chat and play, and handle
  `revoked`.

**Apps with no backend:**

- [ ] Register litak, uptak and variantak (web), and attak (web and desktop):
  redirect URLs and web origins. Allow litak `moderate` and `admin`.
- [ ] Add the PKCE flow. Open the system browser in native apps.

## Open questions

- [ ] Where does the sign-in and consent page live: served by the Go server, or
  a page in playtak-ui?
- [ ] Are three player scopes right, or is one "act as me" scope enough to
  start? (`moderate` and `admin` stay separate either way.)
- [ ] Where does a player disconnect an app: a page in playtak-ui, or only an
  endpoint at first?

## Decided

| Question | Decision |
| --- | --- |
| Does any app call `/v1/auth/login` from a browser today? | No. Every app uses the text protocol, so the CORS change breaks nothing. |
| Which apps are web, which native? | litak, uptak and variantak are web apps. attak is a web app and a desktop app. |
| Can an app use moderator and admin commands? | Yes, with the `moderate` and `admin` scopes, for apps an admin approves, such as litak. |
| Should public apps get a shorter refresh token? | No. 30 days for every app; PlayTak holds no sensitive data. |
| When must text protocol apps move to OAuth? | No date. The text protocol stays until we can confirm nobody uses it; bot maintainers update slowly. |
