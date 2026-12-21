// Package websocket serves the text protocol over WebSocket. Each message
// carries one line; replies are sent as binary frames ending in "\n", which is
// what existing clients expect.
package websocket

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/clientip"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

type Handler struct {
	Acceptor    transport.Acceptor
	Log         *slog.Logger
	IdleTimeout time.Duration // defaults to transport.IdleTimeout
	// ClientIP finds the client's address behind a reverse proxy. Nil uses
	// the connection's own address.
	ClientIP *clientip.Resolver
	// Limit caps connections per client IP. Nil means no cap.
	Limit *transport.ConnLimit
}

var acceptOptions = &websocket.AcceptOptions{
	Subprotocols: []string{"binary"},
	// Clients connect from playtak.com, localhost and other hosts; there are
	// no cookies to protect, so any origin is allowed.
	InsecureSkipVerify: true,
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	remote := r.RemoteAddr
	ip := clientip.Host(remote)
	if h.ClientIP != nil {
		remote = h.ClientIP.IP(r)
		ip = remote
	}
	release, ok := h.Limit.Acquire(ip)
	if !ok {
		h.Log.Warn("too many connections from one IP", "ip", ip, "transport", "websocket")
		http.Error(w, "too many connections", http.StatusTooManyRequests)
		return
	}
	defer release() // runs last, after the session has cleaned up

	socket, err := websocket.Accept(w, r, acceptOptions)
	if err != nil {
		return // Accept has already written an error response
	}
	idle := h.IdleTimeout
	if idle == 0 {
		idle = transport.IdleTimeout
	}
	// Over the limit, the library closes the connection with 1009 itself.
	socket.SetReadLimit(transport.MaxLineBytes)

	connection := &conn{socket: socket, queue: transport.NewQueue(), remote: remote}
	go connection.writeLoop()

	peer := h.Acceptor.Accept(connection)
	defer peer.Closed()
	defer connection.queue.Close(transport.CloseNormal)

	// Not a read context deadline: an expired read context drops the
	// connection without a close frame. Ping frames don't reset it.
	idleTimer := time.AfterFunc(idle, func() { connection.queue.Close(transport.CloseGoingAway) })
	defer idleTimer.Stop()

	for {
		_, data, err := socket.Read(context.Background())
		if err != nil {
			if errors.Is(err, websocket.ErrMessageTooBig) {
				h.Log.Info("websocket message too long", "remote", connection.RemoteAddr())
				connection.queue.Close(transport.CloseError)
			}
			return
		}
		idleTimer.Reset(idle)
		peer.HandleLine(string(data))
	}
}

type conn struct {
	socket *websocket.Conn
	queue  *transport.Queue
	remote string
}

func (c *conn) Send(line string) {
	if !c.queue.Push(line) && c.queue.Reason() == transport.CloseError {
		c.socket.CloseNow()
	}
}

func (c *conn) Close(reason transport.CloseReason) { c.queue.Close(reason) }
func (c *conn) RemoteAddr() string                 { return c.remote }

var closeCodes = map[transport.CloseReason]websocket.StatusCode{
	transport.CloseNormal:    websocket.StatusNormalClosure,
	transport.CloseKicked:    websocket.StatusPolicyViolation,
	transport.CloseGoingAway: websocket.StatusGoingAway,
	transport.CloseError:     websocket.StatusInternalError,
}

// writeLoop sends queued lines until the queue closes, then closes the
// socket with the close reason's code.
func (c *conn) writeLoop() {
	for line := range c.queue.Lines() {
		if err := c.write(line); err != nil {
			c.socket.CloseNow()
			for range c.queue.Lines() {
				// drain so senders never see a stuck queue
			}
			return
		}
	}
	// Waits up to 5s for the client's close frame; a no-op if the library
	// already closed the connection (for example with 1009).
	c.socket.Close(closeCodes[c.queue.Reason()], "")
}

// write sends one line. A timed-out write closes the connection.
func (c *conn) write(line string) error {
	ctx, cancel := context.WithTimeout(context.Background(), transport.WriteTimeout)
	defer cancel()
	return c.socket.Write(ctx, websocket.MessageBinary, []byte(line+"\n"))
}
