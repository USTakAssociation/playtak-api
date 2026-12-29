package session

import (
	"context"
	"strconv"
	"strings"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/chat"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/online"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol/jsonproto"
)

func (s *Session) chatSender(p *online.Player) chat.Sender {
	return chat.Sender{Name: p.Name, Gagged: p.IsGagged(), Session: s}
}

func (s *Session) shout(player *online.Player, command protocol.PostShout) error {
	if err := s.gagged(player); err != nil {
		return err
	}
	var everyone []chat.Member
	for _, other := range s.manager.readySessions() {
		everyone = append(everyone, other)
	}
	return s.manager.chat.Shout(s.chatSender(player), everyone, command.Text)
}

// tell is text's private message: it goes to the private room of the two
// players, which JSON players share. Telling yourself isn't a room.
func (s *Session) tell(player *online.Player, command protocol.SendTell) error {
	target := s.manager.players.FindOnline(command.To)
	if target == nil {
		return s.manager.chat.Tell(s.chatSender(player), command.To, nil, command.Text)
	}
	if strings.EqualFold(target.Name, player.Name) {
		return s.manager.chat.Tell(s.chatSender(player), target.Name, target, command.Text)
	}
	return s.sendPrivate(player, s.private(player, target), command.Text)
}

// openPrivate is chat.open: the private room with the player named name.
func (s *Session) openPrivate(player *online.Player, name string) (protocol.ChatRoom, error) {
	if strings.EqualFold(name, player.Name) {
		return protocol.ChatRoom{}, &protocol.Error{Code: protocol.CodeInvalidField, Message: "You can't open a private room with yourself", Field: "username"}
	}
	target := s.manager.players.FindOnline(name)
	if target == nil {
		return protocol.ChatRoom{}, chat.ErrNotOnline
	}
	return s.private(player, target), nil
}

// private returns the private room of two online players. A new room is
// announced to every connection of both.
func (s *Session) private(player, target *online.Player) protocol.ChatRoom {
	room, created := s.manager.chat.Open(player.Name, target.Name)
	if created {
		player.Send(room)
		target.Send(room)
	}
	return room
}

// sendPrivate sends text in a private room to every connection of both
// players, except the sender's other text connections: text's copy has
// always gone to the sending session only. The other player must be online.
func (s *Session) sendPrivate(player *online.Player, room protocol.ChatRoom, text string) error {
	var others []chat.Member
	if target := s.manager.players.FindOnline(chat.Other(room, player.Name)); target != nil {
		others = members(target)
	}
	senders := []chat.Member{s}
	for _, c := range members(player) {
		if j, ok := c.(interface{ JSON() bool }); ok && j.JSON() && c != chat.Member(s) {
			senders = append(senders, c)
		}
	}
	return s.manager.chat.SendPrivate(s.chatSender(player), room, senders, others, text)
}

func members(p *online.Player) []chat.Member {
	var out []chat.Member
	for _, c := range p.Clients() {
		out = append(out, c)
	}
	return out
}

// gagged refuses a gagged JSON player's message. Text players aren't told:
// only they see a muted copy, as always.
func (s *Session) gagged(p *online.Player) error {
	if s.JSON() && p.IsGagged() {
		return failed(protocol.CodePermissionDenied, "You are gagged")
	}
	return nil
}

// shoutRoom sends to a room. For JSON, the global room is the shout.
func (s *Session) shoutRoom(p *online.Player, command protocol.PostRoomShout) error {
	if s.JSON() && command.Room == jsonproto.GlobalRoom {
		return s.shout(p, protocol.PostShout{Text: command.Text})
	}
	if err := s.gagged(p); err != nil {
		return err
	}
	if s.JSON() && strings.HasPrefix(command.Room, "private:") {
		room, ok := s.manager.chat.PrivateRoom(command.Room)
		if !ok || !chat.IsMember(room, p.Name) {
			return chat.ErrNotInRoom
		}
		return s.sendPrivate(p, room, command.Text)
	}
	return s.manager.chat.ShoutRoom(s.chatSender(p), command.Room, command.Text)
}

// joinRoom joins a room. A text join refused by a game room's rules gets no
// reply: the text protocol has no error for it.
func (s *Session) joinRoom(ctx context.Context, p *online.Player, room string) error {
	if err := s.mayJoin(ctx, p, room); err != nil {
		if !s.JSON() {
			return nil
		}
		return err
	}
	return s.manager.chat.Join(room, s, p.Name)
}

// mayJoin applies the rules on room names. JSON can't join the reserved
// names; text, whose rooms are ordinary, keeps joining them, except game
// rooms. A game room is for a game in progress, which its players can't
// join, or for one that has ended (in games.db).
func (s *Session) mayJoin(ctx context.Context, p *online.Player, room string) error {
	if s.JSON() && (room == jsonproto.GlobalRoom || strings.HasPrefix(room, "private:")) {
		return failed(protocol.CodePermissionDenied, "That room name is reserved")
	}
	idText, isGame := strings.CutPrefix(room, "game:")
	if !isGame {
		return nil
	}
	id, err := strconv.Atoi(idText)
	if err != nil || id < 1 || strconv.Itoa(id) != idText {
		return failed(protocol.CodeNotFound, "No such game")
	}
	if g := s.manager.games.Game(id); g != nil {
		if g.Plays(p.Name) {
			return failed(protocol.CodePermissionDenied, "You play in this game: chat with your opponent in your private room")
		}
		return nil
	}
	return s.finishedGame(ctx, id)
}

// leaveRoom leaves a room. Text has always got OK, joined or not.
func (s *Session) leaveRoom(room string) error {
	if !s.manager.chat.Leave(room, s) && s.JSON() {
		return chat.ErrNotInRoom
	}
	return nil
}
