package websocket

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/clientip"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport/transporttest"
)

func start(t *testing.T, idle time.Duration) (url string, echo *transporttest.Echo) {
	t.Helper()
	echo = transporttest.NewEcho()
	h := &Handler{Acceptor: echo, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), IdleTimeout: idle}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws", echo
}

func dial(t *testing.T, url string, subprotocols ...string) *websocket.Conn {
	t.Helper()
	return dialWith(t, url, &websocket.DialOptions{Subprotocols: subprotocols})
}

func dialWith(t *testing.T, url string, opts *websocket.DialOptions) *websocket.Conn {
	t.Helper()
	ws, _, err := websocket.Dial(context.Background(), url, opts)
	if err != nil {
		t.Fatal(err)
	}
	ws.SetReadLimit(-1)
	t.Cleanup(func() { ws.CloseNow() })
	return ws
}

func read(ws *websocket.Conn) (websocket.MessageType, []byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return ws.Read(ctx)
}

func send(ws *websocket.Conn, typ websocket.MessageType, data string) {
	ws.Write(context.Background(), typ, []byte(data))
}

func expect(t *testing.T, ws *websocket.Conn, want string) {
	t.Helper()
	typ, data, err := read(ws)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if typ != websocket.MessageBinary {
		t.Errorf("message type %d, want binary", typ)
	}
	if string(data) != want+"\n" {
		t.Errorf("got %q, want %q", data, want+"\n")
	}
}

func expectClose(t *testing.T, ws *websocket.Conn, code websocket.StatusCode) {
	t.Helper()
	for {
		_, _, err := read(ws)
		if err == nil {
			continue
		}
		if got := websocket.CloseStatus(err); got != code {
			t.Errorf("close code %d (%v), want %d", got, err, code)
		}
		return
	}
}

func TestMessages(t *testing.T) {
	url, _ := start(t, 0)
	ws := dial(t, url, "binary")
	if ws.Subprotocol() != "binary" {
		t.Errorf("subprotocol %q, want binary", ws.Subprotocol())
	}
	expect(t, ws, "hello")

	send(ws, websocket.MessageBinary, "PING\n")
	expect(t, ws, "echo:PING\n")
	send(ws, websocket.MessageText, "héllo 🐢")
	expect(t, ws, "echo:héllo 🐢")
}

func TestConnectsWithoutSubprotocol(t *testing.T) {
	url, _ := start(t, 0)
	ws := dial(t, url)
	expect(t, ws, "hello")
}

func TestCloseCodes(t *testing.T) {
	for reason, code := range map[string]websocket.StatusCode{
		"normal": websocket.StatusNormalClosure,
		"kicked": websocket.StatusPolicyViolation,
		"away":   websocket.StatusGoingAway,
		"error":  websocket.StatusInternalError,
	} {
		t.Run(reason, func(t *testing.T) {
			url, echo := start(t, 0)
			ws := dial(t, url, "binary")
			expect(t, ws, "hello")
			send(ws, websocket.MessageBinary, "close:"+reason)
			expect(t, ws, "echo:close:"+reason) // queued lines arrive before the close
			expectClose(t, ws, code)
			<-echo.Closed
		})
	}
}

// A replaced login waits on the kicked session, so a kicked client that never
// answers the close (it stopped reading) must not hold it for the full timeout.
func TestKickedClientThatNeverAnswersClosesFast(t *testing.T) {
	url, echo := start(t, 0)
	ws := dial(t, url, "binary")
	expect(t, ws, "hello")
	begin := time.Now()
	send(ws, websocket.MessageBinary, "close:kicked") // and never read again
	select {
	case <-echo.Closed:
		if d := time.Since(begin); d > 750*time.Millisecond {
			t.Errorf("closed after %v, want under 750ms", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Closed not called")
	}
}

func TestIdleTimeoutSendsGoingAway(t *testing.T) {
	url, echo := start(t, 100*time.Millisecond)
	ws := dial(t, url, "binary")
	expect(t, ws, "hello")
	expectClose(t, ws, websocket.StatusGoingAway)
	<-echo.Closed
}

// Each message pushes the idle deadline back, so a client that keeps
// talking stays connected well past one idle period.
func TestActivityKeepsConnectionOpen(t *testing.T) {
	url, _ := start(t, 200*time.Millisecond)
	ws := dial(t, url, "binary")
	expect(t, ws, "hello")
	for range 10 { // 500ms, 2.5 idle periods
		time.Sleep(50 * time.Millisecond)
		send(ws, websocket.MessageBinary, "ping")
		expect(t, ws, "echo:ping")
	}
}

// A command the server takes longer than the idle timeout to handle (for
// example a login waiting on a busy server) doesn't make the client idle:
// it can't send anything the server would read meanwhile. Idle counts again
// once the command returns.
func TestSlowCommandIsNotIdle(t *testing.T) {
	url, echo := start(t, 200*time.Millisecond)
	ws := dial(t, url, "binary")
	expect(t, ws, "hello")
	send(ws, websocket.MessageBinary, "sleep:600")
	expect(t, ws, "echo:sleep:600")
	send(ws, websocket.MessageBinary, "ping") // read only after the sleep returns
	expect(t, ws, "echo:ping")
	expectClose(t, ws, websocket.StatusGoingAway) // and idle again after that
	<-echo.Closed
}

func TestClientDisconnectCallsClosed(t *testing.T) {
	url, echo := start(t, 0)
	ws := dial(t, url, "binary")
	expect(t, ws, "hello")
	ws.Close(websocket.StatusNormalClosure, "")
	select {
	case <-echo.Closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Closed not called")
	}
}

func TestClientIPBehindTrustedProxy(t *testing.T) {
	resolver, err := clientip.NewResolver("127.0.0.1/32,::1/128")
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{Acceptor: transporttest.NewEcho(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)), ClientIP: resolver}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	ws := dialWith(t, "ws"+strings.TrimPrefix(srv.URL, "http"), &websocket.DialOptions{HTTPHeader: http.Header{"X-Real-IP": {"198.51.100.9"}}})
	expect(t, ws, "hello")
	send(ws, websocket.MessageText, "addr")
	expect(t, ws, "echo:addr")
	expect(t, ws, "addr:198.51.100.9")
}

func TestClientIPWithoutResolver(t *testing.T) {
	url, _ := start(t, time.Minute)
	ws := dial(t, url)
	expect(t, ws, "hello")
	send(ws, websocket.MessageText, "addr")
	expect(t, ws, "echo:addr")
	_, data, err := read(ws)
	if err != nil || !strings.HasPrefix(string(data), "addr:127.0.0.1:") {
		t.Errorf("got %q %v, want the connection address", data, err)
	}
}

func TestConnectionsPerIPCapped(t *testing.T) {
	resolver, _ := clientip.NewResolver("127.0.0.1/32,::1/128")
	limit, _ := transport.NewConnLimit(1, "")
	h := &Handler{Acceptor: transporttest.NewEcho(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)), ClientIP: resolver, Limit: limit}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	url := "ws" + strings.TrimPrefix(srv.URL, "http")
	from := func(ip string) (*websocket.Conn, *http.Response, error) {
		return websocket.Dial(context.Background(), url, &websocket.DialOptions{HTTPHeader: http.Header{"X-Real-IP": {ip}}})
	}

	ws, _, err := from("198.51.100.9")
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	expect(t, ws, "hello")
	// Judged by the client IP the proxy reports, not the proxy's own.
	if _, resp, err := from("198.51.100.9"); err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Errorf("second connection from the same client: want 429, got %v %v", resp, err)
	}
	other, _, err := from("198.51.100.10")
	if err != nil {
		t.Fatalf("another client behind the same proxy should connect: %v", err)
	}
	other.CloseNow()
}

// Over the read limit, the client gets 1009 (message too big), as it did with
// gorilla/websocket, and the session is closed.
func TestMessageTooBigCloses(t *testing.T) {
	url, echo := start(t, 0)
	ws := dial(t, url, "binary")
	expect(t, ws, "hello")
	send(ws, websocket.MessageBinary, strings.Repeat("x", transport.MaxLineBytes+1))
	expectClose(t, ws, websocket.StatusMessageTooBig)
	<-echo.Closed
}

// A client that sends a frame header and then withholds the payload while
// the server is closing must not hold the connection open: the library's
// own timeouts don't cover discarding that payload.
func TestCloseIsBoundedWhenClientStallsMidFrame(t *testing.T) {
	echo := transporttest.NewEcho()
	h := &Handler{Acceptor: echo, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), CloseTimeout: time.Second}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	tcp, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tcp.Close() })
	tcp.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprint(tcp, "GET /ws HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"+
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n")
	br := bufio.NewReader(tcp)
	resp, err := http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("handshake: %v %v", resp, err)
	}
	readFrame := func() (opcode byte, payload []byte) {
		t.Helper()
		var h [2]byte
		if _, err := io.ReadFull(br, h[:]); err != nil {
			t.Fatalf("read frame: %v", err)
		}
		payload = make([]byte, h[1]&0x7f) // server frames here are short and unmasked
		if _, err := io.ReadFull(br, payload); err != nil {
			t.Fatalf("read payload: %v", err)
		}
		return h[0] & 0x0f, payload
	}
	readFrame() // hello

	msg := "close-slow:normal"
	// FIN + binary, masked with a zero key so the payload goes as is.
	tcp.Write(append([]byte{0x82, 0x80 | byte(len(msg)), 0, 0, 0, 0}, msg...))
	readFrame() // echo
	if op, _ := readFrame(); op != 0x8 {
		t.Fatalf("opcode %#x, want close", op)
	}
	// The header of a 10-byte binary frame, and none of its payload.
	tcp.Write([]byte{0x82, 0x80 | 10, 0, 0, 0, 0})

	select {
	case <-echo.Closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Closed not called: the close handshake is stuck on the withheld payload")
	}
}
