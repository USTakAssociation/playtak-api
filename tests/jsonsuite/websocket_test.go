package jsonsuite_test

import (
	"testing"

	"tak-tests/internal/client"
)

// Every JSON test runs over WebSocket and telnet, so most text WS tests map
// to their telnet counterparts. This one mixes the two in one game.
func TestWSAndTelnetInteroperate(t *testing.T) {
	white, black := guest(t, client.WebSocket), guest(t, client.Telnet)
	white, black, game := startGameWith(t, white, black, seek5)
	move(t, white, game, "e5")
	moved(t, black, game)
	move(t, black, game, "a1")
	moved(t, white, game)
	text := unique("over the wire ")
	black.Do("chat.send", fields{"room": "global", "text": text})
	message(t, white, "global", text)
	resign(t, white, game)
	over(t, black, game)
}
