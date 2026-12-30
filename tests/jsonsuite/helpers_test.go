// Package jsonsuite_test tests the JSON protocol end to end against a
// running Go server, as ../suite tests the text protocol. MAPPING.md pairs
// every text test with its JSON counterpart. It shares the suite's test
// accounts, so run the two packages one at a time (go test -p 1 ./...).
package jsonsuite_test

import (
	"net/http"
	"os"
	"testing"

	"tak-tests/internal/client"
)

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func telnetAddr() string { return env("TAK_TELNET_ADDR", "localhost:10000") }
func wsAddr() string     { return env("TAK_WS_ADDR", "localhost:9999") }
func httpAddr() string   { return env("TAK_HTTP_ADDR", "localhost:9998") }

// testUser returns a pre-seeded account, as the text suite does.
func testUser(t *testing.T, n int) (string, string) {
	t.Helper()
	if os.Getenv("TAK_SKIP_AUTH_TESTS") == "1" {
		t.Skip("skipping: TAK_SKIP_AUTH_TESTS is set")
	}
	return []string{"", "testuser1", "testuser2", "testuser3"}[n], "password"
}

func adminUser(t *testing.T) (string, string) {
	t.Helper()
	u, p := os.Getenv("TAK_ADMIN_USER"), os.Getenv("TAK_ADMIN_PASS")
	if u == "" || p == "" {
		t.Skip("skipping: TAK_ADMIN_USER and TAK_ADMIN_PASS must be set for admin tests")
	}
	return u, p
}

// both runs f over WebSocket and over telnet after Protocol json.
func both(t *testing.T, f func(t *testing.T, tr client.Transport)) {
	for _, tr := range []client.Transport{client.WebSocket, client.Telnet} {
		t.Run(string(tr), func(t *testing.T) { f(t, tr) })
	}
}

// connect opens a JSON connection and sends session.init.
func connect(t *testing.T, tr client.Transport) *client.JSONClient {
	t.Helper()
	c := client.NewJSON(t, tr, telnetAddr(), wsAddr())
	c.Init()
	return c
}

// guestPool holds guest tokens reused across tests, since the API allows
// 30 token calls a minute per IP. A test gets distinct guests as long as it
// uses at most len(guestPool) of them.
var (
	guestPool [6]string
	nextGuest int
)

// guestToken returns the next pooled guest token.
func guestToken(t *testing.T) string {
	t.Helper()
	i := nextGuest % len(guestPool)
	nextGuest++
	if guestPool[i] == "" {
		guestPool[i] = client.GuestToken(t, httpAddr())
	}
	return guestPool[i]
}

// guest is a guest from the pool, logged in on a new connection.
func guest(t *testing.T, tr client.Transport) *client.JSONClient {
	t.Helper()
	c := connect(t, tr)
	c.Login("guest_token", guestToken(t))
	return c
}

// user is test account n, logged in with an access token.
func user(t *testing.T, tr client.Transport, n int) *client.JSONClient {
	t.Helper()
	name, password := testUser(t, n)
	c := connect(t, tr)
	c.Login("token", client.AccessToken(t, httpAddr(), name, password))
	return c
}

func admin(t *testing.T, tr client.Transport) *client.JSONClient {
	t.Helper()
	name, password := adminUser(t)
	c := connect(t, tr)
	c.Login("token", client.AccessToken(t, httpAddr(), name, password))
	return c
}

func adminToken(t *testing.T) string {
	t.Helper()
	name, password := adminUser(t)
	return client.AccessToken(t, httpAddr(), name, password)
}

// fields is shorthand for a command's fields.
type fields = map[string]any

// seek5 is a white 5x5 seek, 10 minutes plus 30 seconds.
var seek5 = fields{"size": 5, "time": 600000, "increment": 30000, "color": "white"}

// postSeek posts a seek and returns its ID once the poster's seek.added
// arrives.
func postSeek(t *testing.T, c *client.JSONClient, f fields) int {
	t.Helper()
	id := c.Do("seek.create", f).Int("seek")
	c.NextWhere("seek.added", func(m client.Msg) bool { return m.Int("seek") == id })
	return id
}

// startGame starts a 5x5 game between two new guests and returns them,
// white first, with each one's game.start and first game.state read.
func startGame(t *testing.T, tr client.Transport) (white, black *client.JSONClient, game int) {
	t.Helper()
	return startGameWith(t, guest(t, tr), guest(t, tr), seek5)
}

func startGameWith(t *testing.T, white, black *client.JSONClient, seek fields) (*client.JSONClient, *client.JSONClient, int) {
	t.Helper()
	seekID := postSeek(t, white, seek)
	game := black.Do("seek.accept", fields{"seek": seekID}).Int("game")
	for _, c := range []*client.JSONClient{white, black} {
		c.NextWhere("game.start", func(m client.Msg) bool { return m.Int("game") == game })
		c.NextWhere("game.state", func(m client.Msg) bool { return m.Int("game") == game })
	}
	return white, black, game
}

// move plays a move and waits for the mover's game.state.
func move(t *testing.T, c *client.JSONClient, game int, ptn string) client.Msg {
	t.Helper()
	c.Do("game.move", fields{"game": game, "move": ptn})
	return c.NextWhere("game.state", func(m client.Msg) bool { return m.Int("game") == game && m.Str("change") == "move" })
}

// moved waits for a move's game.state on c.
func moved(t *testing.T, c *client.JSONClient, game int) client.Msg {
	t.Helper()
	return c.NextWhere("game.state", func(m client.Msg) bool { return m.Int("game") == game && m.Str("change") == "move" })
}

// openingMoves plays the two opening placements.
func openingMoves(t *testing.T, white, black *client.JSONClient, game int) {
	t.Helper()
	move(t, white, game, "e5")
	moved(t, black, game)
	move(t, black, game, "a1")
	moved(t, white, game)
}

// resign ends a game so it doesn't outlive the test.
func resign(t *testing.T, c *client.JSONClient, game int) {
	t.Helper()
	c.Do("game.resign", fields{"game": game})
	c.NextWhere("game.over", func(m client.Msg) bool { return m.Int("game") == game })
}

func status(code int) bool { return code >= http.StatusOK && code < http.StatusMultipleChoices }
