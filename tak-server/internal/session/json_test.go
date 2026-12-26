package session

import (
	"strings"
	"testing"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

// A WebSocket client that chose JSON gets no text greeting: its first line
// is the reply to its first command.
func TestJSONConnectionHasNoGreeting(t *testing.T) {
	h := newHarness(t, Config{})
	fc := &fakeConn{lines: make(chan string, 100), closed: make(chan struct{}), framing: transport.TextFrames}
	fc.peer = h.m.Accept(fc)
	c := &client{t: t, conn: fc}
	c.send(`{"cmd":"session.ping","id":1}`)
	if got := c.recv(); !strings.HasPrefix(got, `{"evt":"ack","id":1,"ts":`) {
		t.Errorf("first line %q, want the ping's ack", got)
	}
}

// Telnet switches to JSON with "Protocol json"; OK is the last text line.
func TestTelnetSwitchesToJSON(t *testing.T) {
	h := newHarness(t, Config{})
	c := h.connect()
	c.send("Protocol json")
	c.expect("OK")
	c.send("PING")
	if got := c.recv(); !strings.HasPrefix(got, `{"evt":"error","code":"INVALID_JSON",`) {
		t.Errorf("text after the switch: %q, want INVALID_JSON", got)
	}
	c.send(`{"cmd":"session.ping","id":"p"}`)
	if got := c.recv(); !strings.HasPrefix(got, `{"evt":"ack","id":"p",`) {
		t.Errorf("got %q, want the ping's ack", got)
	}
}

// A WebSocket client chooses JSON when connecting, not later.
func TestWebSocketCannotSwitchToJSON(t *testing.T) {
	h := newHarness(t, Config{})
	fc := &fakeConn{lines: make(chan string, 100), closed: make(chan struct{}), framing: transport.BinaryFrames}
	fc.peer = h.m.Accept(fc)
	c := &client{t: t, conn: fc}
	c.expect("Welcome!")
	c.expect("Login or Register")
	c.send("Protocol json")
	c.expect("NOK")
	c.send("PING")
	c.expect("OK")
}
