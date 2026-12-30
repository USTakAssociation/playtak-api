package session

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/clientip"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/game"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/online"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

// commandTimeout bounds the database and service work for one command.
const commandTimeout = 10 * time.Second

// connection is the session's side of the protocol layer (router.Conn):
// events go out through it in the client's wire format.
type connection interface {
	Send(event protocol.Event)
	// Level is what the client can play; see protocol.Codec.
	Level() int
	JSON() bool
	Close(reason transport.CloseReason)
	CloseWith(reason transport.CloseReason, message string)
	RemoteAddr() string
}

// Session is one client connection and what it is logged in as.
type Session struct {
	id      int64
	manager *Manager
	conn    connection
	log     *slog.Logger // fixed at creation; read from any goroutine
	done    chan struct{}

	// Read by other goroutines (broadcasts), written by the read goroutine.
	player   atomic.Pointer[online.Player]
	quitting atomic.Bool
	// keyLogin is set when the connection logged in with a bot API key.
	keyLogin atomic.Bool
	// ready is set once the login messages have been sent; only then does
	// the session receive presence updates, so none arrives before Welcome.
	ready atomic.Bool
	// presenceSeen is the presence version of the last list sent here.
	// Guarded by Manager.presenceMu.
	presenceSeen int64
}

// Send queues event for the client, in its wire format.
func (s *Session) Send(event protocol.Event) { s.conn.Send(event) }

// Level is what the client can play; see protocol.Codec.
func (s *Session) Level() int { return s.conn.Level() }

// Sees reports whether the session is shown seek: a JSON session doesn't
// see seeks addressed to other players. The text protocol shows them all.
func (s *Session) Sees(seek protocol.Seek) bool {
	if seek.Opponent == "" || !s.conn.JSON() {
		return true
	}
	p := s.player.Load()
	return p != nil && (strings.EqualFold(p.Name, seek.Creator) || strings.EqualFold(p.Name, seek.Opponent))
}

// JSON reports whether the client speaks the JSON protocol. Only JSON
// connections attach to games themselves.
func (s *Session) JSON() bool { return s.conn.JSON() }

// APIKeyLogin reports whether the connection logged in with a bot API key.
func (s *Session) APIKeyLogin() bool { return s.keyLogin.Load() }

// LoggedIn reports whether the session has logged in.
func (s *Session) LoggedIn() bool { return s.player.Load() != nil }

// Disconnect closes the connection after delivering queued events.
func (s *Session) Disconnect() { s.conn.Close(transport.CloseKicked) }

// DisconnectFor closes the connection for reason, with message in a JSON
// client's session.closed.
func (s *Session) DisconnectFor(reason transport.CloseReason, message string) {
	s.conn.CloseWith(reason, message)
}

// Done is closed once the session has been fully cleaned up.
func (s *Session) Done() <-chan struct{} { return s.done }

// Closed cleans up after the connection has gone away.
func (s *Session) Closed() {
	s.manager.remove(s)
	if player := s.player.Load(); player != nil {
		s.manager.seeks.Unsubscribe(s)
		s.manager.seeks.Cancel(s)
		s.manager.games.Unsubscribe(s)
		s.manager.games.UnobserveAll(s)
		s.manager.chat.LeaveAll(s)
		s.manager.players.Detach(player, s)
		if !player.Online() {
			s.manager.seeks.RemoveCreator(player.Name) // a JSON player's seeks
			s.manager.chat.Offline(player.Name, func(name string) bool { return s.manager.players.FindOnline(name) != nil })
		}
		for _, g := range s.manager.games.ForPlayer(player.Name) {
			// Wait so the opponent hears about it before the presence update.
			err := g.Detach(s.manager.ctx, player.Name, s)
			if err != nil && !errors.Is(err, game.ErrNotAttached) && !errors.Is(err, game.ErrNotPlaying) {
				s.log.Error("detach from game", "player", player.Name, "game", g.ID(), "err", err)
			}
		}
		s.manager.presenceChange()
	}
	s.log.Debug("disconnected")
	close(s.done)
}

// Handle runs one command from the client and returns what its reply
// carries, or an *protocol.Error saying why it failed. The router renders
// the reply.
func (s *Session) Handle(command protocol.Command) (protocol.Ack, error) {
	if s.quitting.Load() {
		return protocol.Ack{}, nil // the connection is closing; nothing more goes out
	}
	var ack protocol.Ack
	err := s.handle(command, &ack)
	if err == nil {
		return ack, nil
	}
	if e, ok := coded(err); ok {
		return protocol.Ack{}, e
	}
	name := ""
	if p := s.player.Load(); p != nil {
		name = p.Name
	}
	s.log.Error("command failed", "player", name, "command", fmt.Sprintf("%T", command), "err", err)
	return protocol.Ack{}, failed(protocol.CodeServerError, "Something failed on the server")
}

// handle runs command, filling in ack for a reply that carries data.
func (s *Session) handle(command protocol.Command, ack *protocol.Ack) error {
	player := s.player.Load()
	ctx, cancel := context.WithTimeout(s.manager.ctx, commandTimeout)
	defer cancel()

	switch command := command.(type) {
	case protocol.Quit:
		s.quitting.Store(true)
		s.conn.Close(transport.CloseNormal)
	case protocol.Ping:
		if player != nil {
			player.Touch()
		}
	case protocol.ClientName:
		s.clientName(command)
	case protocol.LoginGuest:
		s.loginGuest(ctx, command)
	case protocol.Login:
		s.login(ctx, command)
	case protocol.TokenLogin:
		return s.tokenLogin(ctx, command)
	case protocol.Register:
		s.register(ctx, command)
	case protocol.RegisterMalformed:
		s.Send(protocol.RegistrationFailed{Reason: protocol.RegistrationMalformed})
	case protocol.SendResetToken:
		s.sendResetToken(ctx, command)
	case protocol.ResetPassword:
		s.resetPassword(ctx, command)
	case protocol.ChangePassword:
		s.changePassword(ctx, player, command)
	case protocol.ListSeeks:
		s.manager.seeks.SendList(s)
	case protocol.PostSeek:
		return s.postSeek(ctx, player, command)
	case protocol.CreateSeek:
		return s.createSeek(ctx, player, command, ack)
	case protocol.RematchGame:
		return s.rematchGame(ctx, player, command, ack)
	case protocol.CancelSeek:
		if command.ID != 0 {
			return s.manager.seeks.CancelID(player.Name, command.ID)
		}
		s.manager.seeks.Cancel(s)
	case protocol.Rematch:
		return s.rematch(ctx, player, command)
	case protocol.AcceptSeek:
		g, err := s.manager.games.Accept(ctx, player, s, command.ID)
		if err == nil {
			ack.Game = g.ID()
		}
		return err
	case protocol.ListGames:
		s.manager.games.SendList(s)
	case protocol.PlaceStone:
		return s.placeStone(ctx, player, command)
	case protocol.MoveStack:
		return s.inGame(ctx, player, command.GameID, func(g *game.Game) error {
			return g.Move(ctx, player.Name, command.From, command.To, command.Drops, command.Flattens)
		})
	case protocol.Resign:
		// The game announces the result; there's no OK.
		return s.inGame(ctx, player, command.GameID, func(g *game.Game) error { return g.Resign(ctx, player.Name) })
	case protocol.RequestUndo:
		return s.inGame(ctx, player, command.GameID, func(g *game.Game) error { return g.RequestUndo(ctx, player.Name) })
	case protocol.RemoveUndo:
		return s.withdraw(s.inGame(ctx, player, command.GameID, func(g *game.Game) error { return g.RemoveUndo(ctx, player.Name) }))
	case protocol.DeclineUndo:
		return s.inGame(ctx, player, command.GameID, func(g *game.Game) error { return g.DeclineUndo(ctx, player.Name) })
	case protocol.OfferDraw:
		return s.inGame(ctx, player, command.GameID, func(g *game.Game) error { return g.OfferDraw(ctx, player.Name) })
	case protocol.RemoveDraw:
		return s.withdraw(s.inGame(ctx, player, command.GameID, func(g *game.Game) error { return g.RemoveDraw(ctx, player.Name) }))
	case protocol.DeclineDraw:
		return s.inGame(ctx, player, command.GameID, func(g *game.Game) error { return g.DeclineDraw(ctx, player.Name) })
	case protocol.GiveTime:
		return s.inGame(ctx, player, command.GameID, func(g *game.Game) error { return g.GiveTime(ctx, player.Name) })
	case protocol.Observe:
		// The game answers with what it has so far; there's no OK.
		return s.manager.games.Observe(ctx, player.Name, s, command.GameID)
	case protocol.Unobserve:
		return s.unobserve(ctx, command.GameID)
	case protocol.AttachGame:
		return s.attachGame(ctx, player, command.GameID)
	case protocol.DetachGame:
		return s.detachGame(ctx, player, command.GameID)
	case protocol.SyncGame:
		return s.syncGame(ctx, player, command.GameID)
	case protocol.PostShout:
		return s.shout(player, command)
	case protocol.PostRoomShout:
		return s.shoutRoom(player, command)
	case protocol.JoinRoom:
		return s.joinRoom(ctx, player, command.Room)
	case protocol.LeaveRoom:
		return s.leaveRoom(command.Room)
	case protocol.SendTell:
		return s.tell(player, command)
	case protocol.OpenPrivate:
		room, err := s.openPrivate(player, command.Name)
		ack.Room = room.Room
		return err
	case protocol.Sudo:
		return s.sudo(ctx, player, command, ack)
	case protocol.ShowGame:
		return s.showGame(ctx, player, command)
	case protocol.ShowSquare:
		return s.showSquare(ctx, player, command)
	default:
		return failed(protocol.CodeUnknownCommand, "Unknown command")
	}
	return nil
}

// withdraw passes on a withdrawal's result. The text protocol has always
// answered OK when there was nothing to withdraw.
func (s *Session) withdraw(err error) error {
	if !s.JSON() && errors.Is(err, game.ErrNoOpenOffer) {
		return nil
	}
	return err
}

// ip is the client's address, without a port.
func (s *Session) ip() string { return clientip.Host(s.conn.RemoteAddr()) }

// fail logs an unexpected error and tells the client the command failed.
func (s *Session) fail(op string, err error) {
	name := ""
	if p := s.player.Load(); p != nil {
		name = p.Name
	}
	s.log.Error(op, "player", name, "err", err)
	s.Send(protocol.NOK{})
}
