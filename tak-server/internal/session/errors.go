package session

import (
	"context"
	"errors"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/auth"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/chat"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/game"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/seek"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/tak"
)

// Here rather than in protocol, which can't import the services.
var codes = []struct {
	err  error
	code protocol.Code
}{
	{game.ErrNotPlaying, protocol.CodeNotInGame},
	{game.ErrNotAttached, protocol.CodeGameNotAttached},
	{game.ErrNoOpenOffer, protocol.CodeNoOpenOffer},
	{game.ErrTimeout, protocol.CodeTimeout},
	{game.ErrOutcomeUnknown, protocol.CodeTimeout},
	{context.DeadlineExceeded, protocol.CodeTimeout},
	{context.Canceled, protocol.CodeTimeout},
	{game.ErrNothingToUndo, protocol.CodeNothingToUndo},
	{game.ErrClockNotStarted, protocol.CodeClockNotStarted},
	{game.ErrCantObserve, protocol.CodeNotFound},
	{game.ErrOwnGame, protocol.CodePermissionDenied},
	{game.ErrIncompatible, protocol.CodeUnsupportedVersion},
	{game.ErrCantAccept, protocol.CodeNotFound},
	{game.ErrNotForYou, protocol.CodePermissionDenied},
	{game.ErrGamesInProgress, protocol.CodeGamesInProgress},
	{game.ErrAlreadyPlaying, protocol.CodeAlreadyPlaying},
	{game.ErrTournamentInProgress, protocol.CodeTournamentInProgress},
	{game.ErrNoTournament, protocol.CodePermissionDenied},
	{game.ErrDraining, protocol.CodePermissionDenied},
	{seek.ErrNotFound, protocol.CodeNotFound},
	{seek.ErrNotYours, protocol.CodePermissionDenied},
	{seek.ErrIncompatible, protocol.CodeUnsupportedVersion},
	{tak.ErrNotYourTurn, protocol.CodeNotYourTurn},
	{chat.ErrNotOnline, protocol.CodeNotOnline},
	{chat.ErrNotInRoom, protocol.CodeNotInRoom},
	{chat.ErrTooFast, protocol.CodeRateLimited},
	{chat.ErrTooManyRooms, protocol.CodePermissionDenied},
}

// coded turns an error from a service into the protocol error the client
// is told. It reports false for an error it doesn't know. The message is
// the error's own text, which the text protocol shows as is for chat and
// moves.
func coded(err error) (*protocol.Error, bool) {
	var e *protocol.Error
	if errors.As(err, &e) {
		return e, true
	}
	var limited *auth.RateLimitError
	if errors.As(err, &limited) {
		return &protocol.Error{Code: protocol.CodeRateLimited, Message: "Too many failed logins", RetryMS: limited.RetryAfter.Milliseconds()}, true
	}
	var tooFast *chat.TooFastError
	if errors.As(err, &tooFast) {
		return &protocol.Error{Code: protocol.CodeRateLimited, Message: tooFast.Error(), RetryMS: tooFast.RetryAfter.Milliseconds()}, true
	}
	var cooldown *game.CooldownError
	if errors.As(err, &cooldown) {
		return &protocol.Error{Code: protocol.CodeCooldown, Message: cooldown.Error(), RetryMS: cooldown.Left.Milliseconds()}, true
	}
	for _, c := range codes {
		if errors.Is(err, c.err) {
			return &protocol.Error{Code: c.code, Message: err.Error()}, true
		}
	}
	return nil, false
}

// failed is a command refused for a reason the services don't report as an
// error, such as acting in a game the player isn't in.
func failed(code protocol.Code, message string) *protocol.Error {
	return &protocol.Error{Code: code, Message: message}
}
