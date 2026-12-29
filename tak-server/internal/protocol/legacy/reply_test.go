package legacy

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
)

var (
	ok      = []string{"OK"}
	nok     = []string{"NOK"}
	nothing []string
)

// Every command's reply, on success and on a plain failure: the lines the
// text protocol has always sent.
func TestReplyPerCommand(t *testing.T) {
	failure := &protocol.Error{Code: protocol.CodeNotFound, Message: "gone"}
	tests := []struct {
		command          protocol.Command
		success, failure []string
	}{
		{protocol.PlaceStone{}, ok, nok},
		{protocol.MoveStack{}, ok, nok},
		{protocol.RequestUndo{}, ok, nok},
		{protocol.RemoveUndo{}, ok, nok},
		{protocol.OfferDraw{}, ok, nok},
		{protocol.RemoveDraw{}, ok, nok},
		{protocol.GiveTime{}, ok, nok},
		{protocol.Ping{}, ok, nok},
		{protocol.Unobserve{}, ok, nok},
		{protocol.LeaveRoom{}, ok, nok},
		{protocol.PostShout{}, nothing, []string{"Error:gone"}},
		{protocol.PostRoomShout{}, nothing, []string{"Error:gone"}},
		{protocol.JoinRoom{}, nothing, []string{"Error:gone"}},
		{protocol.SendTell{}, nothing, []string{"Error:gone"}},
		{protocol.ListSeeks{}, nothing, nok},
		{protocol.PostSeek{}, nothing, nok},
		{protocol.CancelSeek{}, nothing, nok},
		{protocol.Rematch{}, nothing, nok},
		{protocol.AcceptSeek{}, nothing, nok},
		{protocol.ListGames{}, nothing, nok},
		{protocol.Resign{}, nothing, nok},
		{protocol.Observe{}, nothing, nok},
		{protocol.ShowGame{}, nothing, nok},
		{protocol.ShowSquare{}, nothing, nok},
		{protocol.Sudo{}, nothing, nok},
		{protocol.Quit{}, nothing, nothing},
		{protocol.SetProtocol{}, nothing, nothing},
		{protocol.ClientName{}, nothing, nothing},
		{protocol.LoginGuest{}, nothing, nothing},
		{protocol.Login{}, nothing, nothing},
		{protocol.Register{}, nothing, nothing},
		{protocol.RegisterMalformed{}, nothing, nothing},
		{protocol.SendResetToken{}, nothing, nothing},
		{protocol.ResetPassword{}, nothing, nothing},
		{protocol.ChangePassword{}, nothing, nothing},
		{protocol.SessionInit{}, nothing, nothing},
		{protocol.TokenLogin{}, nothing, nothing},
		{protocol.CreateSeek{}, nothing, nothing},
		{protocol.RematchGame{}, nothing, nothing},
		{protocol.AttachGame{}, nothing, nothing},
		{protocol.DetachGame{}, nothing, nothing},
		{protocol.SyncGame{}, nothing, nothing},
		{protocol.DeclineDraw{}, nothing, nothing},
		{protocol.DeclineUndo{}, nothing, nothing},
		{protocol.OpenPrivate{}, nothing, nothing},
		{nil, nok, nok}, // not a command
	}
	for _, tt := range tests {
		name := fmt.Sprintf("%T", tt.command)
		if got := Reply(tt.command, nil); !slices.Equal(got, tt.success) {
			t.Errorf("%s succeeded: %q, want %q", name, got, tt.success)
		}
		if got := Reply(tt.command, failure); !slices.Equal(got, tt.failure) {
			t.Errorf("%s failed: %q, want %q", name, got, tt.failure)
		}
	}
	// A command added later without a reply rule would answer NOK, so make
	// sure every command is in the table above.
	if n := len(tests) - 1; n != commandCount {
		t.Errorf("%d commands in the table, want %d", n, commandCount)
	}
}

// commandCount is how many command types protocol has. Update it, and the
// table, when adding one.
const commandCount = 45

// Codes that the game commands show in their own way.
func TestReplyGameCodes(t *testing.T) {
	tests := []struct {
		err  error
		want []string
	}{
		{&protocol.Error{Code: protocol.CodeIllegalMove, Message: "That square is not empty"}, []string{"NOK", "Error:That square is not empty"}},
		{&protocol.Error{Code: protocol.CodeNotYourTurn, Message: "Not your turn"}, []string{"NOK", "Error:Not your turn"}},
		{&protocol.Error{Code: protocol.CodeClockNotStarted, Message: "The clock has not started"}, []string{"NOK", "Error:The clock has not started"}},
		{&protocol.Error{Code: protocol.CodeCooldown, Message: "You can give time again in 9 seconds"}, []string{"Message You can give time again in 9 seconds", "NOK"}},
		{&protocol.Error{Code: protocol.CodeNotInGame, Message: "not playing"}, nok},
		{&protocol.Error{Code: protocol.CodeTimeout, Message: "slow"}, nok},
		// An error that isn't a protocol error is a server error.
		{errors.New("disk full"), nok},
	}
	for _, tt := range tests {
		if got := Reply(protocol.PlaceStone{}, tt.err); !slices.Equal(got, tt.want) {
			t.Errorf("%v: %q, want %q", tt.err, got, tt.want)
		}
	}
}
