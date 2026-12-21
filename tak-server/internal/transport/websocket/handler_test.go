package websocket

import (
	"context"
	"io"
	"log/slog"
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

func TestIdleTimeoutSendsGoingAway(t *testing.T) {
	url, echo := start(t, 100*time.Millisecond)
	ws := dial(t, url, "binary")
	expect(t, ws, "hello")
	expectClose(t, ws, websocket.StatusGoingAway)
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
