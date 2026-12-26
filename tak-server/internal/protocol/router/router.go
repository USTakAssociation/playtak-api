// Package router is the protocol layer between a transport connection and
// its session. It holds the connection's wire format (a protocol.Codec),
// turns incoming lines into commands for the session, and renders the
// session's events back into lines. The session never sees a wire format.
package router

import (
	"log/slog"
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
}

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

// HandleLine parses one line and runs it. Choosing a text protocol version
// is a wire-format change, so the router handles it itself.
func (r *Conn) HandleLine(line string) {
	command := r.currentCodec().Parse(line, r.session.LoggedIn())
	if set, ok := command.(protocol.SetProtocol); ok {
		var codec protocol.Codec = legacy.Codec{Version: set.Version}
		r.codec.Store(&codec)
		r.Send(protocol.OK{})
		return
	}
	err := r.session.Handle(command)
	for _, l := range r.currentCodec().Reply(command, err) {
		r.conn.Send(l)
	}
}

func (r *Conn) Closed() { r.session.Closed() }

// Send renders event in the connection's format and queues it.
func (r *Conn) Send(event protocol.Event) {
	lines, err := r.currentCodec().Format(event)
	if err != nil {
		r.log.Error("format event", "err", err)
		return
	}
	for _, l := range lines {
		r.conn.Send(l)
	}
}

// Level is what the client can play; see protocol.Codec.
func (r *Conn) Level() int { return r.currentCodec().Level() }

func (r *Conn) Close(reason transport.CloseReason) { r.conn.Close(reason) }
func (r *Conn) RemoteAddr() string                 { return r.conn.RemoteAddr() }
