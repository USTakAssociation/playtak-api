package session

import (
	"context"
	"errors"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/auth"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/online"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/seek"
)

// Players can't seek while in a game.
func (s *Session) postSeek(ctx context.Context, p *online.Player, command protocol.PostSeek) error {
	rating, err := s.manager.games.Rating(ctx, p)
	if err != nil {
		return err
	}
	idle := s.manager.games.IfIdle(p.Name, func() {
		_, err = s.manager.seeks.Post(s, seek.Request{Creator: p.Name, Bot: p.IsBot(), Rating: rating, Opponent: command.Opponent, Settings: command.Settings})
	})
	if !idle {
		return inAGame
	}
	return err
}

func (s *Session) rematch(ctx context.Context, p *online.Player, command protocol.Rematch) error {
	rating, err := s.manager.games.Rating(ctx, p)
	if err != nil {
		return err
	}
	var result seek.RematchResult
	idle := s.manager.games.IfIdle(p.Name, func() {
		result, err = s.manager.seeks.Rematch(s, command.GameID, seek.Request{Creator: p.Name, Bot: p.IsBot(), Rating: rating, Opponent: command.Opponent, Settings: command.Settings})
	})
	switch {
	case !idle:
		return inAGame
	case err != nil:
		return err
	case result.AcceptID != 0:
		s.Send(protocol.AcceptRematch{SeekID: result.AcceptID})
	default:
		s.Send(protocol.RematchSeekCreated{SeekID: result.Created.ID})
	}
	return nil
}

// createSeek posts one of a JSON player's seeks. A player may have several,
// and may post while playing.
func (s *Session) createSeek(ctx context.Context, p *online.Player, command protocol.CreateSeek, ack *protocol.Ack) error {
	settings := command.Settings
	switch {
	case p.Guest && command.Rated != nil && *command.Rated:
		return failed(protocol.CodePermissionDenied, "Guests can't post rated seeks")
	case settings.Tournament && (p.Guest || p.IsBot()):
		return failed(protocol.CodePermissionDenied, "Guests and bots can't post tournament seeks")
	}
	if p.Guest {
		settings.Unrated = true
	}
	opponent := command.Opponent
	if opponent != "" {
		if guest := s.manager.players.FindOnline(opponent); guest != nil && guest.Guest {
			opponent = guest.Name
		} else if record, err := s.manager.auth.Registered(ctx, opponent); err == nil {
			opponent = record.Name
		} else if errors.Is(err, auth.ErrNoSuchPlayer) {
			return failed(protocol.CodeNotFound, "No such player: "+opponent)
		} else {
			return err
		}
	}
	rating, err := s.manager.games.Rating(ctx, p)
	if err != nil {
		return err
	}
	created, err := s.manager.seeks.Create(s, seek.Request{
		Creator: p.Name, Bot: p.IsBot(), Rating: rating, Opponent: opponent,
		OneGamePerOpponent: command.OneGamePerOpponent, Settings: settings,
	})
	if err != nil {
		return err
	}
	ack.Seek = created.ID
	return nil
}

// inAGame refuses a seek from a player in a game. The text protocol allows
// one game at a time; JSON's own rules come with its seeks.
var inAGame = failed(protocol.CodePermissionDenied, "You are in a game")
