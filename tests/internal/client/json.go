package client

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// Msg is one decoded JSON event.
type Msg map[string]any

// Evt is the event's name.
func (m Msg) Evt() string { s, _ := m["evt"].(string); return s }

// Str returns a string field, or "".
func (m Msg) Str(field string) string { s, _ := m[field].(string); return s }

// Int returns a number field as an int, or 0.
func (m Msg) Int(field string) int { f, _ := m[field].(float64); return int(f) }

// Bool returns a boolean field, or false.
func (m Msg) Bool(field string) bool { b, _ := m[field].(bool); return b }

// Raw is the event as sent, without "ts".
func (m Msg) Raw() string { s, _ := m["\x00raw"].(string); return s }

var reTS = regexp.MustCompile(`,"ts":\d+`)

// Transport picks how a JSON client connects.
type Transport string

const (
	WebSocket Transport = "ws"     // the playtak.json.v1 subprotocol
	Telnet    Transport = "telnet" // the text greeting, then Protocol json
)

// JSONClient is one JSON-protocol connection, over WebSocket or telnet.
type JSONClient struct {
	t      *testing.T
	cID    int
	send   func(string) error
	recv   func(time.Time) (string, error)
	close  func()
	nextID int
	idMu   sync.Mutex
	Name   string
}

// NewJSON connects over transport. Telnet consumes the text greeting and
// switches with Protocol json. The connection closes when the test ends.
func NewJSON(t *testing.T, transport Transport, telnetAddr, wsAddr string) *JSONClient {
	t.Helper()
	c := &JSONClient{t: t, cID: int(atomic.AddUint64(&globalConnectionCounter, 1))}
	switch transport {
	case WebSocket:
		u := url.URL{Scheme: "ws", Host: wsAddr, Path: "/"}
		dialer := websocket.Dialer{HandshakeTimeout: DefaultTimeout, Subprotocols: []string{"playtak.json.v1"}}
		conn, resp, err := dialer.Dial(u.String(), nil)
		if err != nil {
			t.Fatalf("json ws: connect to %s: %v", wsAddr, err)
		}
		if resp.Header.Get("Sec-WebSocket-Protocol") != "playtak.json.v1" {
			t.Fatalf("json ws: server chose subprotocol %q", resp.Header.Get("Sec-WebSocket-Protocol"))
		}
		var mu sync.Mutex
		c.send = func(line string) error {
			mu.Lock()
			defer mu.Unlock()
			return conn.WriteMessage(websocket.TextMessage, []byte(line))
		}
		// A WebSocket read that times out breaks the connection, so one
		// goroutine reads and recv waits on it with a timer instead.
		type frame struct {
			line string
			err  error
		}
		frames := make(chan frame, 64)
		go func() {
			for {
				kind, msg, err := conn.ReadMessage()
				if err == nil && kind != websocket.TextMessage {
					err = fmt.Errorf("got a binary frame: %q", msg)
				}
				frames <- frame{string(msg), err}
				if err != nil {
					close(frames)
					return
				}
			}
		}()
		var last error
		c.recv = func(deadline time.Time) (string, error) {
			timer := time.NewTimer(time.Until(deadline))
			defer timer.Stop()
			select {
			case f, ok := <-frames:
				if !ok {
					return "", last
				}
				last = f.err
				return f.line, f.err
			case <-timer.C:
				return "", os.ErrDeadlineExceeded
			}
		}
		c.close = func() { conn.Close() }
	case Telnet:
		conn, err := net.DialTimeout("tcp", telnetAddr, DefaultTimeout)
		if err != nil {
			t.Fatalf("json telnet: connect to %s: %v", telnetAddr, err)
		}
		r := bufio.NewReader(conn)
		c.send = func(line string) error { _, err := io.WriteString(conn, line+"\n"); return err }
		c.recv = func(deadline time.Time) (string, error) {
			conn.SetReadDeadline(deadline)
			line, err := r.ReadString('\n')
			return strings.TrimRight(line, "\r\n"), err
		}
		c.close = func() { conn.Close() }
		for _, want := range []string{"Welcome!", "Login or Register"} {
			if got := c.recvLine(); got != want {
				t.Fatalf("json telnet: greeting %q, want %q", got, want)
			}
		}
		c.SendRaw("Protocol json")
		if got := c.recvLine(); got != "OK" {
			t.Fatalf("json telnet: Protocol json got %q", got)
		}
	default:
		t.Fatalf("unknown transport %q", transport)
	}
	t.Cleanup(c.Close)
	return c
}

// Close closes the connection.
func (c *JSONClient) Close() { c.close() }

// SendRaw sends a line as given.
func (c *JSONClient) SendRaw(line string) {
	c.t.Helper()
	c.t.Logf("J → %s (#%d)", line, c.cID)
	if err := c.send(line); err != nil {
		c.t.Fatalf("json: send: %v", err)
	}
}

// Send sends cmd with fields and a new id, and returns the id.
func (c *JSONClient) Send(cmd string, fields map[string]any) int {
	c.t.Helper()
	c.idMu.Lock()
	c.nextID++
	id := c.nextID
	c.idMu.Unlock()
	m := map[string]any{"cmd": cmd, "id": id}
	for k, v := range fields {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	c.SendRaw(string(b))
	return id
}

func (c *JSONClient) recvLine() string {
	c.t.Helper()
	line, err := c.recv(time.Now().Add(DefaultTimeout))
	if err != nil {
		c.t.Fatalf("json: recv (#%d): %v", c.cID, err)
	}
	return line
}

func decode(t *testing.T, line string) Msg {
	t.Helper()
	var m Msg
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		t.Fatalf("json: not JSON: %q", line)
	}
	if _, ok := m["ts"]; !ok {
		t.Errorf("json: event without ts: %s", line)
	}
	m["\x00raw"] = reTS.ReplaceAllString(line, "")
	return m
}

// Recv returns the next event.
func (c *JSONClient) Recv() Msg {
	c.t.Helper()
	line := c.recvLine()
	c.t.Logf("J ← %s (#%d)", line, c.cID)
	return decode(c.t, line)
}

// Next skips events until one named evt, and returns it.
func (c *JSONClient) Next(evt string) Msg {
	c.t.Helper()
	for {
		if m := c.Recv(); m.Evt() == evt {
			return m
		}
	}
}

// NextWhere skips events until one named evt for which ok is true.
func (c *JSONClient) NextWhere(evt string, ok func(Msg) bool) Msg {
	c.t.Helper()
	for {
		if m := c.Recv(); m.Evt() == evt && ok(m) {
			return m
		}
	}
}

// Reply skips events until the ack or error for id, and returns it.
func (c *JSONClient) Reply(id int) Msg {
	c.t.Helper()
	for {
		m := c.Recv()
		if (m.Evt() == "ack" || m.Evt() == "error") && m.Int("id") == id {
			return m
		}
	}
}

// Ack waits for id's reply and fails unless it is an ack.
func (c *JSONClient) Ack(id int) Msg {
	c.t.Helper()
	m := c.Reply(id)
	if m.Evt() != "ack" {
		c.t.Fatalf("json: command %d failed: %s", id, m.Raw())
	}
	return m
}

// Do sends a command and returns its ack, failing on an error.
func (c *JSONClient) Do(cmd string, fields map[string]any) Msg {
	c.t.Helper()
	return c.Ack(c.Send(cmd, fields))
}

// Fail sends a command and checks that it fails with code.
func (c *JSONClient) Fail(cmd string, fields map[string]any, code string) Msg {
	c.t.Helper()
	m := c.Reply(c.Send(cmd, fields))
	if m.Evt() != "error" || m.Str("code") != code {
		c.t.Errorf("json: %s: got %s, want error %s", cmd, m.Raw(), code)
	}
	return m
}

// Quiet waits for window and fails if an event named one of evts arrives
// (any event, if evts is empty).
func (c *JSONClient) Quiet(window time.Duration, evts ...string) {
	c.t.Helper()
	deadline := time.Now().Add(window)
	for {
		line, err := c.recv(deadline)
		if err != nil {
			return // the deadline passed
		}
		m := decode(c.t, line)
		if len(evts) == 0 || containsStr(evts, m.Evt()) {
			c.t.Errorf("json: unexpected event %s", m.Raw())
		}
	}
}

// Closed waits for the server to close the connection, and returns the
// session.closed event it sent first.
func (c *JSONClient) Closed() Msg {
	c.t.Helper()
	m := c.Next("session.closed")
	if _, err := c.recv(time.Now().Add(DefaultTimeout)); err == nil {
		c.t.Errorf("json: the server sent more after session.closed")
	}
	return m
}

// Dropped waits for the server to close the connection without a
// session.closed, failing if any event arrives first.
func (c *JSONClient) Dropped() {
	c.t.Helper()
	line, err := c.recv(time.Now().Add(DefaultTimeout))
	if err == nil {
		c.t.Errorf("json: got %s, want the connection closed", line)
	} else if errors.Is(err, os.ErrDeadlineExceeded) {
		c.t.Errorf("json: the connection stayed open")
	}
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// Init sends session.init and returns its ack.
func (c *JSONClient) Init() Msg {
	c.t.Helper()
	return c.Do("session.init", map[string]any{"version": "1.0", "client_name": "tak-tests", "client_version": "1"})
}

// Login sends session.login with one credential field and returns the
// welcome, after the lists that follow it.
func (c *JSONClient) Login(field, value string) Msg {
	c.t.Helper()
	c.Do("session.login", map[string]any{field: value})
	w := c.Next("session.welcome")
	c.Next("session.online")
	c.Name = w.Str("username")
	return w
}

// REST calls the HTTP API and decodes a JSON object reply.
// A 429 asking to wait up to a minute is waited out and retried, so test
// runs close together share the per-IP limit instead of failing.
func REST(t *testing.T, httpAddr, method, path, token string, body any) (int, Msg) {
	t.Helper()
	for {
		code, m, wait := rest(t, httpAddr, method, path, token, body)
		if code != http.StatusTooManyRequests || wait <= 0 || wait > time.Minute {
			return code, m
		}
		t.Logf("rest %s %s: rate limited, retrying in %s", method, path, wait)
		time.Sleep(wait)
	}
}

func rest(t *testing.T, httpAddr, method, path, token string, body any) (int, Msg, time.Duration) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		json.NewEncoder(&buf).Encode(body)
	}
	req, _ := http.NewRequest(method, "http://"+httpAddr+path, &buf)
	req.Header.Set("X-Client-Name", "tak-tests/1")
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("rest %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	var m Msg
	json.NewDecoder(resp.Body).Decode(&m)
	wait, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
	return resp.StatusCode, m, time.Duration(wait) * time.Second
}

// GuestToken reserves a guest and returns its token.
func GuestToken(t *testing.T, httpAddr string) string {
	t.Helper()
	code, m := REST(t, httpAddr, http.MethodPost, "/v1/auth/guest", "", nil)
	if code != http.StatusOK {
		t.Fatalf("guest token: %d %v", code, m)
	}
	return m.Str("guestToken")
}

// AccessToken logs in over REST and returns the access token.
func AccessToken(t *testing.T, httpAddr, username, password string) string {
	t.Helper()
	code, m := REST(t, httpAddr, http.MethodPost, "/v1/auth/login", "", map[string]string{"username": username, "password": password})
	if code != http.StatusOK {
		t.Fatalf("login %s: %d %v", username, code, m)
	}
	return m.Str("accessToken")
}
