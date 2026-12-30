package session

import (
	"context"
	"strings"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/moderation"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/online"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
)

// sudo runs a moderator or admin command. Anyone else gets NOK; otherwise
// text echoes the command, then its result, and JSON gets an ack or error.
// A broadcast reaches text clients as the line given and JSON clients as
// session.notice.
func (s *Session) sudo(ctx context.Context, p *online.Player, command protocol.Sudo, ack *protocol.Ack) error {
	if !moderation.Allowed(p) {
		return failed(protocol.CodePermissionDenied, "You may not do this")
	}
	if !s.JSON() {
		s.Send(protocol.SudoReply{Text: "> " + command.Text})
	}
	r := s.manager.moderation.Run(ctx, p, command)
	if !s.JSON() {
		for _, line := range r.Replies {
			s.Send(protocol.SudoReply{Text: line})
		}
	}
	if r.Broadcast != "" {
		for _, o := range s.manager.readySessions() {
			o.Send(protocol.RawLine{Text: r.Broadcast})
		}
	}
	if !s.JSON() {
		return nil
	}
	if r.Code != "" {
		return failed(r.Code, strings.Join(r.Replies, "; "))
	}
	switch command.Action {
	case protocol.SudoList:
		ack.Usernames = append([]string{}, r.Usernames...)
	case protocol.SudoMod, protocol.SudoUnmod, protocol.SudoAdmin, protocol.SudoUnadmin, protocol.SudoBot, protocol.SudoUnbot:
		ack.Changed = &r.Changed
	}
	return nil
}
