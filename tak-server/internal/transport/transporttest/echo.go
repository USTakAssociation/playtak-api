// Package transporttest provides a simple Acceptor for transport tests.
package transporttest

import (
	"strconv"
	"strings"
	"time"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

// Echo greets each connection with "hello" and replies to every line with
// "echo:<line>". The line "close:<normal|kicked|away|error|full>" then closes the
// connection with that reason ("close-slow:<reason>" does too, then takes
// 300ms to return), "flood" queues more lines than a connection
// may have pending, "burst:<n>[:<tag>]" sends lines "1" to "<n>", each after "<tag> ", "addr" replies "addr:<RemoteAddr>", and "sleep:<ms>"
// takes that long to return, like a command that waits on the server.
type Echo struct {
	Closed chan struct{} // receives once per closed connection
	// Farewell makes connections end with "bye:<reason>".
	Farewell bool
}

func NewEcho() *Echo { return &Echo{Closed: make(chan struct{}, 100)} }

func (e *Echo) Accept(c transport.Conn) transport.Peer {
	c.Send("hello")
	return &echoPeer{e: e, c: c}
}

var reasons = map[string]transport.CloseReason{
	"normal": transport.CloseNormal,
	"kicked": transport.CloseKicked,
	"away":   transport.CloseIdle,
	"error":  transport.CloseMessageTooBig,
	"full":   transport.CloseSendQueueFull,
}

type echoPeer struct {
	e *Echo
	c transport.Conn
}

func (p *echoPeer) HandleLine(line string) {
	p.c.Send("echo:" + line)
	if r, ok := strings.CutPrefix(line, "close:"); ok {
		p.c.Close(reasons[r])
	}
	if r, ok := strings.CutPrefix(line, "close-slow:"); ok {
		p.c.Close(reasons[r])
		time.Sleep(300 * time.Millisecond) // the connection closes while no read is waiting
	}
	if ms, ok := strings.CutPrefix(line, "sleep:"); ok {
		n, _ := strconv.Atoi(ms)
		time.Sleep(time.Duration(n) * time.Millisecond)
	}
	if n, ok := strings.CutPrefix(line, "burst:"); ok {
		n, tag, _ := strings.Cut(n, ":")
		count, _ := strconv.Atoi(n)
		for i := range count {
			p.c.Send(strings.TrimPrefix(tag+" ", " ") + strconv.Itoa(i+1))
		}
	}
	if line == "addr" {
		p.c.Send("addr:" + p.c.RemoteAddr())
	}
	if line == "flood" {
		// About 16 MB: more than the kernel's socket buffers can absorb, so
		// a client that doesn't read really does fall behind.
		for range 2 * transport.SendQueueSize {
			p.c.Send(strings.Repeat("x", 8*1024))
		}
	}
}

func (p *echoPeer) Closed() { p.e.Closed <- struct{}{} }

func (p *echoPeer) Farewell(reason transport.CloseReason) string {
	if !p.e.Farewell {
		return ""
	}
	return "bye:" + reason.String()
}
