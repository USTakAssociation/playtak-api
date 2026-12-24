// Package websocket serves the text protocol over WebSocket. Each message
// carries one line; replies are sent as binary frames ending in "\n", which is
// what existing clients expect.
package websocket

import (
	"bufio"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/clientip"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

type Handler struct {
	Acceptor    transport.Acceptor
	Log         *slog.Logger
	IdleTimeout time.Duration // defaults to transport.IdleTimeout
	// CloseTimeout bounds the whole close handshake, after which the
	// connection is dropped. Defaults to 10s.
	CloseTimeout time.Duration
	// ClientIP finds the client's address behind a reverse proxy. Nil uses
	// the connection's own address.
	ClientIP *clientip.Resolver
	// Limit caps connections per client IP. Nil means no cap.
	Limit *transport.ConnLimit
}

// kickCloseTimeout caps CloseTimeout for kicked connections.
const kickCloseTimeout = 250 * time.Millisecond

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

	hijacked := &hijackRecorder{ResponseWriter: w}
	socket, err := websocket.Accept(hijacked, r, acceptOptions)
	if err != nil {
		return // Accept has already written an error response
	}
	idle := h.IdleTimeout
	if idle == 0 {
		idle = transport.IdleTimeout
	}
	// Over the limit, the library closes the connection with 1009 itself.
	socket.SetReadLimit(transport.MaxLineBytes)

	closeTimeout := h.CloseTimeout
	if closeTimeout == 0 {
		closeTimeout = 10 * time.Second
	}

	connection := &conn{socket: socket, raw: hijacked.conn, queue: transport.NewQueue(), remote: remote}
	go connection.writeLoop(closeTimeout)

	peer := h.Acceptor.Accept(connection)
	defer peer.Closed()
	defer connection.queue.Close(transport.CloseNormal)

	// Not a read context deadline: an expired read context drops the
	// connection without a close frame. Ping frames don't count.
	// Reset can't stop a callback that has already started, so the callback
	// checks the last activity under the same lock the read loop updates it
	// with: a message either counts or arrived after the connection closed.
	// Idle means the client sent nothing while the server was waiting for
	// it, as with telnet's read deadline: time spent handling the client's
	// last line doesn't count, since no new line is read until it returns.
	var mu sync.Mutex
	lastRead := time.Now()
	handling := false
	var idleTimer *time.Timer
	checkIdle := func() {
		mu.Lock()
		defer mu.Unlock()
		if handling {
			idleTimer.Reset(idle)
			return
		}
		if left := idle - time.Since(lastRead); left > 0 {
			idleTimer.Reset(left)
			return
		}
		connection.queue.Close(transport.CloseGoingAway)
	}
	mu.Lock()
	idleTimer = time.AfterFunc(idle, checkIdle)
	mu.Unlock()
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
		mu.Lock()
		handling = true
		mu.Unlock()
		peer.HandleLine(string(data))
		mu.Lock()
		handling = false
		lastRead = time.Now()
		mu.Unlock()
	}
}

// hijackRecorder keeps the network connection Accept takes over, so the
// connection can be dropped at once even while the library is busy closing.
type hijackRecorder struct {
	http.ResponseWriter
	conn net.Conn
}

func (h *hijackRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	c, rw, err := http.NewResponseController(h.ResponseWriter).Hijack()
	h.conn = c
	return c, rw, err
}

type conn struct {
	socket *websocket.Conn
	raw    net.Conn // under socket; closing it unblocks every read and write
	queue  *transport.Queue
	remote string
}

// Send never blocks: socket.CloseNow would wait for a Close in progress.
func (c *conn) Send(line string) {
	if !c.queue.Push(line) && c.queue.Reason() == transport.CloseError {
		c.raw.Close()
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
func (c *conn) writeLoop(closeTimeout time.Duration) {
	for line := range c.queue.Lines() {
		if err := c.write(line); err != nil {
			c.socket.CloseNow()
			for range c.queue.Lines() {
				// drain so senders never see a stuck queue
			}
			return
		}
	}
	// The library's own 5s limits don't cover discarding a data frame's
	// payload, so a client that stops partway through a frame could hold
	// Close (and the handler's Read) forever. Drop the connection instead.
	// A replaced login waits for the kicked session (holding the login lock),
	// and a dropped client never answers, so don't wait long for it.
	if c.queue.Reason() == transport.CloseKicked {
		closeTimeout = min(closeTimeout, kickCloseTimeout)
	}
	force := time.AfterFunc(closeTimeout, func() { c.raw.Close() })
	defer force.Stop()
	// A no-op if the library already closed the connection (for example
	// with 1009).
	c.socket.Close(closeCodes[c.queue.Reason()], "")
}

// write sends one line. A timed-out write closes the connection.
func (c *conn) write(line string) error {
	ctx, cancel := context.WithTimeout(context.Background(), transport.WriteTimeout)
	defer cancel()
	return c.socket.Write(ctx, websocket.MessageBinary, []byte(line+"\n"))
}
