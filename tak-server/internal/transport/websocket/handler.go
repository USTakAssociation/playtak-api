// Package websocket serves both protocols over WebSocket. The text protocol
// sends each line as a binary frame ending in "\n", which is what existing
// clients expect. JSON, chosen when connecting, sends each message as a text
// frame and may be compressed.
package websocket

import (
	"bufio"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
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

// jsonSubprotocol chooses JSON v1; so does the query "?protocol=json&v=1".
const jsonSubprotocol = "playtak.json.v1"

var (
	acceptOptions = &websocket.AcceptOptions{
		Subprotocols: []string{"binary"},
		// Clients connect from playtak.com, localhost and other hosts; there
		// are no cookies to protect, so any origin is allowed.
		InsecureSkipVerify: true,
	}
	jsonAcceptOptions = &websocket.AcceptOptions{
		Subprotocols:       []string{jsonSubprotocol},
		InsecureSkipVerify: true,
		// Not context takeover: that keeps a 1.2 MB writer per connection.
		CompressionMode: websocket.CompressionNoContextTakeover,
	}
)

// wantsJSON reports whether the client asked for JSON v1. An unknown
// version gets the text protocol, whose greeting tells the client so.
func wantsJSON(r *http.Request) bool {
	q := r.URL.Query()
	if q.Get("protocol") == "json" && q.Get("v") == "1" {
		return true
	}
	for _, h := range r.Header.Values("Sec-WebSocket-Protocol") {
		for p := range strings.SplitSeq(h, ",") {
			if strings.TrimSpace(p) == jsonSubprotocol {
				return true
			}
		}
	}
	return false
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

	json := wantsJSON(r)
	options := acceptOptions
	if json {
		options = jsonAcceptOptions
	}
	hijacked := &hijackRecorder{ResponseWriter: w}
	socket, err := websocket.Accept(hijacked, r, options)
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

	connection := &conn{socket: socket, raw: hijacked.conn, cork: hijacked.cork, queue: transport.NewQueue(), remote: remote, json: json}
	peer := h.Acceptor.Accept(connection) // lines it sends wait in the queue
	connection.peer = peer
	go connection.writeLoop(closeTimeout)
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
		connection.queue.Close(transport.CloseIdle)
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
				connection.queue.Close(transport.CloseMessageTooBig)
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
// connection can be dropped at once even while the library is busy closing,
// and puts a corkConn between it and the library.
type hijackRecorder struct {
	http.ResponseWriter
	conn net.Conn
	cork *corkConn
}

func (h *hijackRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	c, rw, err := http.NewResponseController(h.ResponseWriter).Hijack()
	if err != nil {
		return c, rw, err
	}
	// Anything already buffered goes out before the library writes through
	// the cork.
	if err := rw.Writer.Flush(); err != nil {
		c.Close()
		return nil, nil, err
	}
	h.conn = c
	h.cork = &corkConn{Conn: c}
	return h.cork, bufio.NewReadWriter(rw.Reader, bufio.NewWriterSize(h.cork, rw.Writer.Size())), nil
}

// corkConn holds the library's writes while the write loop sends a batch of
// lines, so a burst goes out in one syscall rather than one per line, as
// telnet's buffered writer does. Outside a batch, writes (pongs, the close
// frame) go straight through.
type corkConn struct {
	net.Conn
	mu     sync.Mutex
	corked bool
	buf    []byte
}

func (c *corkConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.corked {
		c.buf = append(c.buf, p...)
		return len(p), nil
	}
	return c.Conn.Write(p)
}

func (c *corkConn) hold() {
	c.mu.Lock()
	c.corked = true
	c.mu.Unlock()
}

// release sends the held writes. A client that doesn't take them within
// transport.WriteTimeout gets an error, as a single slow write would.
func (c *corkConn) release() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.corked = false
	if len(c.buf) == 0 {
		return nil
	}
	c.Conn.SetWriteDeadline(time.Now().Add(transport.WriteTimeout))
	_, err := c.Conn.Write(c.buf)
	c.Conn.SetWriteDeadline(time.Time{})
	c.buf = c.buf[:0]
	if cap(c.buf) > keptHeldBytes {
		c.buf = nil // thousands of idle connections shouldn't each keep a burst's buffer
	}
	return err
}

const (
	// maxHeldBytes bounds a batch: the write loop releases once it has held
	// this much.
	maxHeldBytes = 64 << 10
	// keptHeldBytes is the largest batch buffer kept between batches.
	keptHeldBytes = 4 << 10
)

type conn struct {
	socket *websocket.Conn
	raw    net.Conn // under socket; closing it unblocks every read and write
	cork   *corkConn
	queue  *transport.Queue
	remote string
	json   bool
	peer   transport.Peer // set before the write loop starts
}

// Send never blocks: socket.CloseNow would wait for a Close in progress.
// A text client too slow to keep up is dropped at once; a JSON one is told
// why first (see writeLoop).
func (c *conn) Send(line string) {
	if !c.queue.Push(line) && c.queue.Reason() == transport.CloseSendQueueFull && !c.json {
		c.raw.Close()
	}
}

func (c *conn) Framing() transport.Framing {
	if c.json {
		return transport.TextFrames
	}
	return transport.BinaryFrames
}

func (c *conn) Close(reason transport.CloseReason) { c.queue.Close(reason) }
func (c *conn) RemoteAddr() string                 { return c.remote }

// textCloseCodes are the text protocol's close codes, as they always were.
var textCloseCodes = map[transport.CloseReason]websocket.StatusCode{
	transport.CloseNormal:   websocket.StatusNormalClosure,
	transport.CloseKicked:   websocket.StatusPolicyViolation,
	transport.CloseIdle:     websocket.StatusGoingAway,
	transport.CloseShutdown: websocket.StatusGoingAway,
	transport.CloseRestart:  websocket.StatusGoingAway,
	transport.CloseBanned:   websocket.StatusPolicyViolation, // as kicked always was
	transport.CloseRevoked:  websocket.StatusPolicyViolation,
	// Text clients can't log in with a key; listed so every reason has a code.
	transport.CloseAPIKeyReplaced: websocket.StatusPolicyViolation,
	transport.CloseAPIKeyRevoked:  websocket.StatusPolicyViolation,
	transport.CloseMessageTooBig:  websocket.StatusInternalError,
	transport.CloseSendQueueFull:  websocket.StatusInternalError,
}

// jsonCloseCodes are the JSON protocol's, one per reason (see the spec's
// "Closing").
var jsonCloseCodes = map[transport.CloseReason]websocket.StatusCode{
	transport.CloseNormal:         websocket.StatusNormalClosure,
	transport.CloseKicked:         4003,
	transport.CloseIdle:           4000,
	transport.CloseShutdown:       websocket.StatusGoingAway,
	transport.CloseRestart:        websocket.StatusServiceRestart,
	transport.CloseBanned:         4004,
	transport.CloseRevoked:        4005,
	transport.CloseAPIKeyReplaced: 4006,
	transport.CloseAPIKeyRevoked:  4007,
	transport.CloseMessageTooBig:  websocket.StatusMessageTooBig,
	transport.CloseSendQueueFull:  4002,
}

// queueFullCloseTimeout bounds telling a JSON client it fell behind.
const queueFullCloseTimeout = time.Second

// writeLoop sends queued lines until the queue closes, then sends the
// peer's farewell and closes the socket with the close reason's code. A JSON
// client that fell behind gets no more of its queue, only the farewell.
func (c *conn) writeLoop(closeTimeout time.Duration) {
	for line := range c.queue.Lines() {
		if c.queue.Reason() == transport.CloseSendQueueFull {
			continue // drain: only JSON connections are still open here
		}
		if err := c.writeBatch(line); err != nil {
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
	reason := c.queue.Reason()
	switch reason {
	case transport.CloseKicked:
		closeTimeout = min(closeTimeout, kickCloseTimeout)
	case transport.CloseSendQueueFull:
		closeTimeout = min(closeTimeout, queueFullCloseTimeout)
	}
	force := time.AfterFunc(closeTimeout, func() { c.raw.Close() })
	defer force.Stop()
	codes := textCloseCodes
	if c.json {
		codes = jsonCloseCodes
	}
	// shortcut: over the read limit the library has already closed with
	// 1009, so that farewell fails; raise the limit ourselves if clients
	// need session.closed for message_too_big.
	if line := c.peer.Farewell(reason); line != "" {
		ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
		c.write(ctx, line)
		cancel()
	}
	// A no-op if the library already closed the connection (for example
	// with 1009).
	c.socket.Close(codes[reason], "")
}

// write sends one line in the connection's framing.
func (c *conn) write(ctx context.Context, line string) error {
	if c.json {
		return c.socket.Write(ctx, websocket.MessageText, []byte(line))
	}
	return c.socket.Write(ctx, websocket.MessageBinary, []byte(line+"\n"))
}

// writeBatch sends first and every line queued behind it, one message each,
// in a single network write. It stops at an empty queue, so a lone line isn't
// delayed. A timed-out write closes the connection.
func (c *conn) writeBatch(first string) error {
	ctx, cancel := context.WithTimeout(context.Background(), transport.WriteTimeout)
	defer cancel()
	c.cork.hold()
	err := c.write(ctx, first)
	for held := len(first); err == nil && held < maxHeldBytes; {
		var line string
		var ok bool
		select {
		case line, ok = <-c.queue.Lines():
		default:
		}
		if !ok {
			break // empty, or closed: the caller's loop sees the close
		}
		err = c.write(ctx, line)
		held += len(line)
	}
	if releaseErr := c.cork.release(); err == nil {
		err = releaseErr
	}
	return err
}
