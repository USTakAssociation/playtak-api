package legacy

import (
	"errors"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
)

// Reply renders the answer to command as the text protocol always has: the
// reply each command has sent since the Java server, which differs by
// command. err is nil on success, otherwise an *protocol.Error.
func Reply(command protocol.Command, err error) []string {
	var e *protocol.Error
	if err != nil && !errors.As(err, &e) {
		e = &protocol.Error{Code: protocol.CodeServerError}
	}
	switch command.(type) {
	case protocol.PlaceStone, protocol.MoveStack, protocol.RequestUndo, protocol.RemoveUndo,
		protocol.OfferDraw, protocol.RemoveDraw, protocol.GiveTime:
		switch {
		case e == nil:
			return []string{"OK"}
		case e.Code == protocol.CodeCooldown:
			return []string{"Message " + e.Message, "NOK"}
		case e.Code == protocol.CodeIllegalMove, e.Code == protocol.CodeNotYourTurn, e.Code == protocol.CodeClockNotStarted:
			return []string{"NOK", "Error:" + e.Message}
		}
		return []string{"NOK"}
	case protocol.Ping, protocol.Unobserve, protocol.LeaveRoom:
		return okOrNOK(e)
	case protocol.PostShout, protocol.PostRoomShout, protocol.JoinRoom, protocol.SendTell:
		if e == nil {
			return nil
		}
		return []string{"Error:" + e.Message}
	case protocol.ListSeeks, protocol.PostSeek, protocol.CancelSeek, protocol.Rematch, protocol.AcceptSeek,
		protocol.ListGames, protocol.Resign, protocol.Observe, protocol.ShowGame, protocol.ShowSquare, protocol.Sudo:
		// Success is answered by events (the list, the game, the position).
		if e == nil {
			return nil
		}
		return []string{"NOK"}
	case protocol.Quit, protocol.SetProtocol, protocol.ClientName, protocol.LoginGuest, protocol.Login,
		protocol.Register, protocol.RegisterMalformed, protocol.SendResetToken, protocol.ResetPassword,
		protocol.ChangePassword, protocol.SessionInit, protocol.TokenLogin, protocol.CreateSeek, protocol.RematchGame,
		protocol.AttachGame, protocol.DetachGame, protocol.SyncGame, protocol.DeclineDraw, protocol.DeclineUndo,
		protocol.OpenPrivate:
		// Commands for one format only, or ones answered by events: they
		// send their own replies, which JSON never needs.
		return nil
	}
	return []string{"NOK"} // not a command
}

func okOrNOK(e *protocol.Error) []string {
	if e == nil {
		return []string{"OK"}
	}
	return []string{"NOK"}
}
