package session

import (
	"context"
	"errors"
	"strings"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/auth"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/games"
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
		_, err = s.manager.seeks.Post(s, seek.Request{Creator: p.Name, Bot: p.IsBot(), Unrated: p.IsUnrated(), Rating: rating, Opponent: command.Opponent, Settings: command.Settings})
	})
	if !idle {
		return errInAGame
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
		result, err = s.manager.seeks.Rematch(s, command.GameID, seek.Request{Creator: p.Name, Bot: p.IsBot(), Unrated: p.IsUnrated(), Rating: rating, Opponent: command.Opponent, Settings: command.Settings}, true)
	})
	switch {
	case !idle:
		return errInAGame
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
	if strings.EqualFold(opponent, p.Name) {
		return &protocol.Error{Code: protocol.CodeInvalidField, Message: "You can't address a seek to yourself", Field: "opponent"}
	}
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
	var created seek.Seek
	free := s.manager.games.IfNoTournament(p.Name, func() {
		created, err = s.manager.seeks.Create(s, seek.Request{
			Creator: p.Name, Bot: p.IsBot(), Unrated: p.IsUnrated(), Rating: rating, Opponent: opponent,
			OneGamePerOpponent: command.OneGamePerOpponent, Settings: settings,
		})
	})
	if !free {
		return errInATournament
	}
	if err != nil {
		return err
	}
	ack.Seek = created.ID
	return nil
}

// rematchGame offers a JSON player a rematch of a finished game, with the
// settings read from the game history, so it works after a restart. If
// the opponent already offered one, it accepts theirs instead.
func (s *Session) rematchGame(ctx context.Context, p *online.Player, command protocol.RematchGame, ack *protocol.Ack) error {
	// A game that just ended may still be on its way to the database. The
	// pending file is read first: a result leaves it only once the
	// database has it.
	pending, isPending := s.manager.results.Lookup(command.GameID)
	finished, err := s.manager.history.ByID(ctx, command.GameID)
	if err == nil && isPending && finished.Result == unfinished {
		finished.Result = pending.Result
	}
	if errors.Is(err, games.ErrNotFound) || (err == nil && finished.Result == unfinished) {
		return failed(protocol.CodeNotFound, "No such finished game")
	}
	if err != nil {
		return err
	}
	// shortcut: guests are matched by name, so after a restart a new guest
	// with an old guest's name could rematch their games; random guest
	// names would fix it if it becomes a problem.
	color, opponent := protocol.Black, finished.PlayerBlack
	switch p.Name {
	case finished.PlayerWhite:
	case finished.PlayerBlack:
		color, opponent = protocol.White, finished.PlayerWhite
	default:
		return failed(protocol.CodeNotInGame, "You didn't play that game")
	}
	settings := rematchSettings(finished)
	settings.Color = color // the color the opponent played
	switch {
	case settings.Tournament && p.IsBot():
		return failed(protocol.CodePermissionDenied, "Bots can't play tournament games")
	case protocol.IsGuestName(opponent) && s.manager.players.Lookup(opponent) == nil:
		return failed(protocol.CodeNotFound, "That guest is gone")
	}
	rating, err := s.manager.games.Rating(ctx, p)
	if err != nil {
		return err
	}
	var result seek.RematchResult
	free := s.manager.games.IfNoTournament(p.Name, func() {
		result, err = s.manager.seeks.Rematch(s, command.GameID, seek.Request{
			Creator: p.Name, Bot: p.IsBot(), Unrated: p.IsUnrated(), Rating: rating, Opponent: opponent, Settings: settings,
		}, false)
	})
	if !free {
		return errInATournament
	}
	if err != nil {
		return err
	}
	if result.AcceptID == 0 {
		ack.Seek = result.Created.ID
		return nil
	}
	g, err := s.manager.games.Accept(ctx, p, s, result.AcceptID)
	if err != nil {
		return err
	}
	ack.Game = g.ID()
	return nil
}

// unfinished is the result games.db holds for a game in progress.
const unfinished = "0-0"

// rematchSettings are a finished game's settings, as games.db stores them.
func rematchSettings(g games.Game) protocol.GameSettings {
	settings := protocol.GameSettings{
		Size: g.Size, Time: g.TimerTime, Increment: g.TimerInc, IncrementScales: g.IncrementScales != 0,
		Komi: g.Komi, Pieces: g.Pieces, Capstones: g.Capstones, Unrated: g.Unrated != 0, Tournament: g.Tournament != 0,
		ExtraTimeTrigger: g.ExtraTimeTrigger, ExtraTimeAmount: g.ExtraTimeAmount,
	}
	if g.Opening == protocol.OpeningDoubleBlackStack.PTN() {
		settings.Opening = protocol.OpeningDoubleBlackStack
	}
	// Old games stored -1 for the standard pieces.
	if standard, ok := protocol.StandardPieces[g.Size]; ok {
		if settings.Pieces < 0 {
			settings.Pieces = standard.Pieces
		}
		if settings.Capstones < 0 {
			settings.Capstones = standard.Capstones
		}
	}
	return settings
}

// errInAGame refuses a seek from a player in a game. The text protocol allows
// one game at a time; JSON's own rules come with its seeks.
var errInAGame = failed(protocol.CodePermissionDenied, "You are in a game")

var errInATournament = failed(protocol.CodeTournamentInProgress, "You are in a tournament game")
