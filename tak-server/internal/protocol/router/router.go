// Package router is the protocol layer between a transport connection and
// its session. It holds the connection's wire format (a protocol.Codec),
// turns incoming lines into commands for the session, and renders the
// session's events back into lines. The session never sees a wire format.
package router

import (
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol/legacy"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

// Session is what a router passes commands to.
type Session interface {
	// Handle runs one command and returns nil, or an *protocol.Error saying
	// why it failed; the router renders the reply. It is called
	// sequentially, from the connection's read goroutine.
	Handle(command protocol.Command) error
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
}

// maxHeld bounds the lines held back during one command.
// shortcut: past it, the events go out ahead of the reply; a command causing
// this many events for its own connection would fill the send queue anyway.
const maxHeld = transport.SendQueueSize

var _ transport.Peer = (*Conn)(nil)

// New returns a router for c that starts in codec. Bind must be called
// before the transport delivers any line.
func New(c transport.Conn, codec protocol.Codec, log *slog.Logger) *Conn {
	r := &Conn{conn: c, log: log}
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
	if err == nil {
		if set, ok := command.(protocol.SetProtocol); ok {
			var next protocol.Codec = legacy.Codec{Version: set.Version}
			r.codec.Store(&next)
			r.Send(protocol.OK{})
			return
		}
		r.setHolding(codec.HoldsEvents())
		err = r.session.Handle(command)
	}
	r.reply(codec.Reply(command, id, err))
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

// Level is what the client can play; see protocol.Codec.
func (r *Conn) Level() int { return r.currentCodec().Level() }

func (r *Conn) Close(reason transport.CloseReason) { r.conn.Close(reason) }
func (r *Conn) RemoteAddr() string                 { return r.conn.RemoteAddr() }
