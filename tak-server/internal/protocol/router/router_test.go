package router

import (
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol/jsonproto"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol/legacy"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

type lines []string

func (l *lines) Send(line string)            { *l = append(*l, line) }
func (l *lines) Close(transport.CloseReason) {}
func (l *lines) RemoteAddr() string          { return "test" }
func (l *lines) Framing() transport.Framing  { return transport.Lines }

type session struct {
	got    []protocol.Command
	during func() // runs inside Handle, e.g. to send events
	err    error  // what Handle returns
}

func (s *session) Handle(c protocol.Command) (protocol.Ack, error) {
	s.got = append(s.got, c)
	if s.during != nil {
		s.during()
	}
	return protocol.Ack{}, s.err
}
func (s *session) LoggedIn() bool { return false }
func (s *session) Closed()        {}

func TestProtocolSwitchesTheFormat(t *testing.T) {
	var out lines
	r := New(&out, legacy.Codec{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s := &session{}
	r.Bind(s)

	r.Send(protocol.GameTime{GameID: 1, White: 5000, Black: 6000})
	r.HandleLine("Protocol 7")
	r.Send(protocol.GameTime{GameID: 1, White: 5000, Black: 6000})
	want := lines{"Game#1 Time 5 6", "OK", "Game#1 Timems 5000 6000"}
	if len(out) != len(want) {
		t.Fatalf("sent %q, want %q", out, want)
	}
	for i := range want {
		if out[i] != want[i] {
			t.Errorf("line %d: %q, want %q", i, out[i], want[i])
		}
	}
	if len(s.got) != 0 {
		t.Errorf("the session got %v; Protocol is the router's", s.got)
	}
	// Text Protocol 7 is still only Protocol 4's level, never JSON 1.x's.
	if got := r.Level(); got != 4 {
		t.Errorf("level %d after Protocol 7, want 4", got)
	}

	r.HandleLine("PING")
	if len(s.got) != 1 {
		t.Errorf("PING not passed to the session: %v", s.got)
	}
}

// The router renders the session's result as the codec's reply, after any
// events the command sent.
func TestReplyFollowsTheCommandsEvents(t *testing.T) {
	var out lines
	r := New(&out, legacy.Codec{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s := &session{}
	r.Bind(s)
	s.during = func() { r.Send(protocol.ServerMessage{Text: "hello"}) }
	r.HandleLine("PING")
	s.during, s.err = nil, &protocol.Error{Code: protocol.CodeNotInGame}
	r.HandleLine("PING")
	want := lines{"Message hello", "OK", "NOK"}
	if len(out) != len(want) {
		t.Fatalf("sent %q, want %q", out, want)
	}
	for i := range want {
		if out[i] != want[i] {
			t.Errorf("line %d: %q, want %q", i, out[i], want[i])
		}
	}
}

// holding is the text format with a reply that must come before the events.
type holding struct{ legacy.Codec }

func (holding) HoldsEvents() bool { return true }

func TestHeldEventsFollowTheReply(t *testing.T) {
	var out lines
	r := New(&out, holding{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s := &session{}
	r.Bind(s)
	s.during = func() { r.Send(protocol.ServerMessage{Text: "hello"}) }
	r.HandleLine("PING")
	s.during = nil
	r.Send(protocol.ServerMessage{Text: "after"})
	want := lines{"OK", "Message hello", "Message after"}
	if len(out) != len(want) {
		t.Fatalf("sent %q, want %q", out, want)
	}
	for i := range want {
		if out[i] != want[i] {
			t.Errorf("line %d: %q, want %q", i, out[i], want[i])
		}
	}
}

// Past maxHeld the events go out before the reply, still in order.
func TestTooManyHeldEventsGoOutInOrder(t *testing.T) {
	var out lines
	r := New(&out, holding{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s := &session{}
	r.Bind(s)
	s.during = func() {
		for range maxHeld + 2 {
			r.Send(protocol.ServerMessage{Text: "x"})
		}
	}
	r.HandleLine("PING")
	if len(out) != maxHeld+3 || out[len(out)-1] != "OK" {
		t.Fatalf("sent %d lines ending %q, want %d ending OK", len(out), out[len(out)-1], maxHeld+3)
	}
}

func TestFarewellOnlyInJSON(t *testing.T) {
	var out lines
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if got := New(&out, legacy.Codec{}, log).Farewell(transport.CloseKicked); got != "" {
		t.Errorf("text farewell %q, want none", got)
	}
	r := New(&out, jsonproto.Codec{}, log)
	if got := r.Farewell(transport.CloseIdle); !strings.HasPrefix(got, `{"evt":"session.closed","reason":"idle","message":`) {
		t.Errorf("JSON farewell %q", got)
	}
	if got := r.Farewell(transport.CloseRestart); !strings.HasPrefix(got, `{"evt":"session.closed","reason":"restart","message":"Server restarting","retry_ms":10000,`) {
		t.Errorf("JSON restart farewell %q", got)
	}
	if got := r.Farewell(transport.CloseNormal); got != "" {
		t.Errorf("farewell %q after the client quit, want none", got)
	}
}

// A JSON connection may send 40 commands at once, then 20 a second.
func TestJSONCommandRate(t *testing.T) {
	var out lines
	r := New(&out, jsonproto.Codec{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s := &session{}
	r.Bind(s)
	for range commandBurst + 1 {
		r.HandleLine(`{"cmd":"session.ping","id":1}`)
	}
	if len(s.got) != commandBurst {
		t.Errorf("%d commands ran, want %d", len(s.got), commandBurst)
	}
	if last := out[len(out)-1]; !strings.HasPrefix(last, `{"evt":"error","id":1,"code":"RATE_LIMITED","message":"Too many commands","retry_ms":`) {
		t.Errorf("last reply %s, want RATE_LIMITED with retry_ms", last)
	}
}
