// Package telnet serves the text protocol over raw TCP, one line per message.
package telnet

import (
	"bufio"
	"context"
	"errors"
	"log/slog"
	"net"
	"time"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/clientip"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

type Server struct {
	Acceptor    transport.Acceptor
	Log         *slog.Logger
	IdleTimeout time.Duration // defaults to transport.IdleTimeout
	// Limit caps connections per client IP. Nil means no cap.
	Limit *transport.ConnLimit
}

// Serve accepts connections on ln until ctx is cancelled.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	for {
		netConn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return err
		}
		go s.handle(netConn)
	}
}

type conn struct {
	netConn net.Conn
	queue   *transport.Queue
	peer    transport.Peer // set before the write loop starts
}

func (c *conn) Send(line string) {
	if !c.queue.Push(line) && c.queue.Reason() == transport.CloseSendQueueFull {
		// Too slow to keep up: drop the socket now rather than draining a
		// full queue into it.
		// shortcut: JSON over telnet gets no session.closed for this, as
		// WebSocket does; add it if telnet bots need the reason.
		c.netConn.Close()
	}
}

func (c *conn) Close(reason transport.CloseReason) { c.queue.Close(reason) }
func (c *conn) RemoteAddr() string                 { return c.netConn.RemoteAddr().String() }
func (c *conn) Framing() transport.Framing         { return transport.Lines }

func (s *Server) handle(netConn net.Conn) {
	ip := clientip.Host(netConn.RemoteAddr().String())
	release, ok := s.Limit.Acquire(ip)
	if !ok {
		s.Log.Warn("too many connections from one IP", "ip", ip, "transport", "telnet")
		netConn.Close()
		return
	}
	defer release() // runs last, after the session has cleaned up
	idle := s.IdleTimeout
	if idle == 0 {
		idle = transport.IdleTimeout
	}
	connection := &conn{netConn: netConn, queue: transport.NewQueue()}
	peer := s.Acceptor.Accept(connection) // lines it sends wait in the queue
	connection.peer = peer
	go connection.writeLoop()
	defer peer.Closed()
	defer connection.queue.Close(transport.CloseNormal)

	r := bufio.NewReaderSize(netConn, transport.MaxLineBytes)
	for {
		netConn.SetReadDeadline(time.Now().Add(idle))
		line, err := r.ReadSlice('\n')
		if err != nil {
			var ne net.Error
			switch {
			case errors.Is(err, bufio.ErrBufferFull):
				s.Log.Info("telnet line too long", "remote", connection.RemoteAddr())
				connection.queue.Close(transport.CloseMessageTooBig)
			case errors.As(err, &ne) && ne.Timeout():
				connection.queue.Close(transport.CloseIdle)
			}
			return
		}
		peer.HandleLine(string(line[:len(line)-1]))
	}
}

// writeLoop sends queued lines until the queue closes, then closes the socket.
func (c *conn) writeLoop() {
	defer c.netConn.Close()
	writer := bufio.NewWriter(c.netConn)
	failed := false
	for line := range c.queue.Lines() {
		if failed {
			continue // drain so senders never see a stuck queue
		}
		c.netConn.SetWriteDeadline(time.Now().Add(transport.WriteTimeout))
		writer.WriteString(line)
		writer.WriteByte('\n')
		// Flush once the queue is momentarily empty, batching bursts.
		if len(c.queue.Lines()) == 0 {
			if err := writer.Flush(); err != nil {
				failed = true
				c.netConn.Close()
			}
		}
	}
	if !failed {
		if line := c.peer.Farewell(c.queue.Reason()); line != "" {
			writer.WriteString(line)
			writer.WriteByte('\n')
		}
		c.netConn.SetWriteDeadline(time.Now().Add(transport.WriteTimeout))
		writer.Flush()
	}
}
