// Package router is the protocol layer between a transport connection and
// its session. It holds the connection's wire format (a protocol.Codec),
// turns incoming lines into commands for the session, and renders the
// session's events back into lines. The session never sees a wire format.
package router

import (
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/time/rate"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol/jsonproto"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol/legacy"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

// Session is what a router passes commands to.
type Session interface {
	// Handle runs one command and returns what its reply carries, or an
	// *protocol.Error saying why it failed; the router renders the reply.
	// It is called sequentially, from the connection's read goroutine.
	Handle(command protocol.Command) (protocol.Ack, error)
	// LoggedIn reports whether the session is logged in, which decides
	// which text commands are available.
	LoggedIn() bool
	// Closed cleans up once the connection has gone away.
	Closed()
}

// Conn is one connection's protocol layer. It implements transport.Peer for
// the transport, and sends events for the session.
type Conn struct {
	conn    transport.Conn
	log     *slog.Logger
	codec   atomic.Pointer[protocol.Codec]
	session Session

	// mu orders lines onto the connection and guards the events held back
	// while a command runs, for a codec whose reply must come first.
	mu      sync.Mutex
	holding bool
	held    []string

	limiter *rate.Limiter // JSON commands; used only from HandleLine
	// closeMessage, if set, replaces the close reason's usual message.
	closeMessage atomic.Pointer[string]
}

// maxHeld bounds the lines held back during one command.
// shortcut: past it, the events go out ahead of the reply; a command causing
// this many events for its own connection would fill the send queue anyway.
const maxHeld = transport.SendQueueSize

var _ transport.Peer = (*Conn)(nil)

// New returns a router for c that starts in codec. Bind must be called
// before the transport delivers any line.
func New(c transport.Conn, codec protocol.Codec, log *slog.Logger) *Conn {
	r := &Conn{conn: c, log: log, limiter: rate.NewLimiter(commandRate, commandBurst)}
	r.codec.Store(&codec)
	return r
}

// Bind sets the session that receives this connection's commands.
func (r *Conn) Bind(s Session) { r.session = s }

func (r *Conn) currentCodec() protocol.Codec { return *r.codec.Load() }

// HandleLine parses one line and runs it, then sends the reply. Choosing a
// text protocol version is a wire-format change, so the router handles it
// itself. A line the codec can't read is answered without the session.
func (r *Conn) HandleLine(line string) {
	codec := r.currentCodec()
	command, id, err := codec.Parse(line, r.session.LoggedIn())
	var ack protocol.Ack
	if _, json := codec.(jsonproto.Codec); json {
		if limited := r.allow(); limited != nil {
			command, err = nil, limited
		}
	}
	if err == nil {
		switch c := command.(type) {
		case protocol.SetProtocol:
			r.setProtocol(c)
			return
		case protocol.SessionInit:
			r.init(codec, c, id)
			return
		}
		r.setHolding(codec.HoldsEvents())
		ack, err = r.session.Handle(command)
	}
	r.reply(codec.Reply(command, id, ack, err))
}

// Commands per JSON connection: 20 a second, in bursts of up to 40.
const (
	commandRate  = 20
	commandBurst = 40
)

// allow counts one JSON line against the connection's command rate, and
// returns a RATE_LIMITED error over it. Lines the codec refused count too,
// so junk can't be sent faster than commands.
func (r *Conn) allow() *protocol.Error {
	reservation := r.limiter.Reserve()
	wait := reservation.Delay()
	if wait == 0 {
		return nil
	}
	reservation.Cancel()
	return &protocol.Error{Code: protocol.CodeRateLimited, Message: "Too many commands", RetryMS: max(wait.Milliseconds(), 1)}
}

// init answers session.init and moves the connection to the version agreed.
// A major version the server doesn't speak closes the connection.
func (r *Conn) init(codec protocol.Codec, init protocol.SessionInit, id protocol.ID) {
	if init.Major != 1 {
		r.reply(codec.Reply(init, id, protocol.Ack{}, &protocol.Error{Code: protocol.CodeUnsupportedVersion, Message: "This server speaks JSON protocol version 1"}))
		r.conn.Close(transport.CloseNormal)
		return
	}
	r.log.Info("client software", "client", init.ClientName, "version", init.ClientVersion, "protocol", jsonproto.Version(init))
	var next protocol.Codec = jsonproto.Codec{Minor: jsonproto.Minor(init), Initialized: true}
	r.codec.Store(&next)
	r.reply(codec.Reply(init, id, protocol.Ack{}, nil))
}

// setProtocol switches the text protocol version, or switches a telnet
// connection to JSON for good. A WebSocket client picks JSON when connecting
// instead. The text parser offers the command only before login, so the
// session has no text-protocol state to carry over, and no events yet that
// could arrive after the OK in text.
func (r *Conn) setProtocol(set protocol.SetProtocol) {
	var next protocol.Codec = legacy.Codec{Version: set.Version}
	if set.JSON {
		if r.conn.Framing() != transport.Lines {
			r.Send(protocol.NOK{})
			return
		}
		r.Send(protocol.OK{}) // the last text line
		next = jsonproto.Codec{}
		r.codec.Store(&next)
		return
	}
	r.codec.Store(&next)
	r.Send(protocol.OK{})
}

// restartRetry is how long clients wait to reconnect after a restart.
// shortcut: fixed guess at a deploy's downtime, tune once real deploy times
// are known (or drop to near zero with a blue/green swap).
const restartRetry = 10 * time.Second

// closeMessages are session.closed's messages, for people.
var closeMessages = map[transport.CloseReason]string{
	transport.CloseKicked:         "You were disconnected by a moderator or a newer login",
	transport.CloseIdle:           "Nothing received from you for 60 seconds",
	transport.CloseShutdown:       "Server shutting down",
	transport.CloseRestart:        "Server restarting",
	transport.CloseBanned:         "A moderator banned you",
	transport.CloseRevoked:        "An admin revoked your tokens",
	transport.CloseAPIKeyReplaced: "The bot's API key was replaced",
	transport.CloseAPIKeyRevoked:  "The bot's API key was revoked",
	transport.CloseMessageTooBig:  "You sent a message over 64 KB",
	transport.CloseSendQueueFull:  "Messages arrived faster than you read them",
}

// Farewell is session.closed in the connection's format; the text protocol
// has none. A client that quit isn't told why.
func (r *Conn) Farewell(reason transport.CloseReason) string {
	if reason == transport.CloseNormal {
		return ""
	}
	closed := protocol.SessionClosed{Reason: reason.String(), Message: closeMessages[reason]}
	if m := r.closeMessage.Load(); m != nil {
		closed.Message = *m
	}
	if reason == transport.CloseRestart {
		closed.RetryMS = restartRetry.Milliseconds()
	}
	lines, err := r.currentCodec().Format(closed)
	if err != nil || len(lines) == 0 {
		return ""
	}
	return lines[0]
}

// CloseWith closes the connection like Close, with message in its
// session.closed instead of the reason's usual one.
func (r *Conn) CloseWith(reason transport.CloseReason, message string) {
	r.closeMessage.Store(&message)
	r.Close(reason)
}

func (r *Conn) setHolding(on bool) {
	r.mu.Lock()
	r.holding = on
	r.mu.Unlock()
}

// reply sends a command's reply, then the events held back while it ran.
func (r *Conn) reply(lines []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, l := range lines {
		r.conn.Send(l)
	}
	for _, l := range r.held {
		r.conn.Send(l)
	}
	r.held, r.holding = nil, false
}

func (r *Conn) Closed() { r.session.Closed() }

// Send renders event in the connection's format and queues it.
func (r *Conn) Send(event protocol.Event) {
	lines, err := r.currentCodec().Format(event)
	if err != nil {
		r.log.Error("format event", "err", err)
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.holding {
		r.held = append(r.held, lines...)
		if len(r.held) <= maxHeld {
			return
		}
		// Too many to hold: stop holding, keeping the events in order.
		lines, r.held, r.holding = r.held, nil, false
	}
	for _, l := range lines {
		r.conn.Send(l)
	}
}

// JSON reports whether the connection speaks the JSON protocol.
func (r *Conn) JSON() bool {
	_, ok := r.currentCodec().(jsonproto.Codec)
	return ok
}

// Level is what the client can play; see protocol.Codec.
func (r *Conn) Level() int { return r.currentCodec().Level() }

func (r *Conn) Close(reason transport.CloseReason) { r.conn.Close(reason) }
func (r *Conn) RemoteAddr() string                 { return r.conn.RemoteAddr() }
