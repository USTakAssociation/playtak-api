package session

import (
	"context"
	"errors"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/games"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/game"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/online"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/tak"
)

// gameFor returns the game with id if p is playing in it, else nil.
func (s *Session) gameFor(p *online.Player, id int) *game.Game {
	if g := s.manager.games.Game(id); g != nil && g.Plays(p.Name) {
		return g
	}
	return nil
}

// errNotInGame refuses a command for a game the player isn't playing.
var errNotInGame = failed(protocol.CodeNotInGame, "You are not playing in that game")

// inGame runs an action in p's game id, which a JSON connection must be
// attached to. Any error the game gives that isn't one of its own is a rule
// the action broke.
func (s *Session) inGame(ctx context.Context, p *online.Player, id int, action func(*game.Game) error) error {
	g := s.manager.games.Game(id)
	switch {
	case g == nil:
		return errNoSuchGame
	case !g.Plays(p.Name):
		return errNotInGame
	}
	if s.JSON() {
		attached, err := g.Attached(ctx, s)
		if err != nil {
			return endedMeanwhile(err)
		}
		if !attached {
			return game.ErrNotAttached
		}
	}
	err := endedMeanwhile(action(g))
	if err == nil {
		return nil
	}
	if e, ok := coded(err); ok {
		return e
	}
	return failed(protocol.CodeIllegalMove, err.Error())
}

func (s *Session) placeStone(ctx context.Context, player *online.Player, command protocol.PlaceStone) error {
	kind := tak.Flat
	switch {
	case command.Capstone:
		kind = tak.Capstone
	case command.Wall:
		kind = tak.Wall
	}
	return s.inGame(ctx, player, command.GameID, func(g *game.Game) error { return g.Place(ctx, player.Name, command.Square, kind) })
}

func (s *Session) showGame(ctx context.Context, player *online.Player, command protocol.ShowGame) error {
	g := s.gameFor(player, command.GameID)
	if g == nil {
		return errNotInGame
	}
	tps, err := g.TPS(ctx, player.Name)
	if err != nil {
		return err
	}
	s.Send(protocol.PositionShown{GameID: command.GameID, TPS: tps})
	return nil
}

func (s *Session) showSquare(ctx context.Context, player *online.Player, command protocol.ShowSquare) error {
	g := s.gameFor(player, command.GameID)
	if g == nil {
		return errNotInGame
	}
	stack, err := g.SquareString(ctx, player.Name, command.Square)
	if err != nil {
		return err
	}
	s.Send(protocol.SquareShown{GameID: command.GameID, Stack: stack})
	return nil
}

var errNoSuchGame = failed(protocol.CodeNotFound, "No such game in progress")

// gameInProgress returns game id for a connection that can display it.
func (s *Session) gameInProgress(id int) (*game.Game, error) {
	g := s.manager.games.Game(id)
	switch {
	case g == nil:
		return nil, errNoSuchGame
	case s.Level() < g.Info().RequiredLevel():
		return nil, failed(protocol.CodeUnsupportedVersion, "Your client can't display that game")
	}
	return g, nil
}

// endedMeanwhile reports a game that ended while a command waited for it as
// not found, not as the player not being in it.
func endedMeanwhile(err error) error {
	if errors.Is(err, game.ErrNotPlaying) {
		return errNoSuchGame
	}
	return err
}

func (s *Session) attachGame(ctx context.Context, p *online.Player, id int) error {
	if g := s.manager.games.Game(id); g != nil && !g.Plays(p.Name) {
		return errNotInGame
	}
	g, err := s.gameInProgress(id)
	if err != nil {
		return err
	}
	return endedMeanwhile(g.Attach(ctx, p.Name, s))
}

// detachGame stops this connection getting a game. A game that has ended
// detached everyone already, so that succeeds too.
func (s *Session) detachGame(ctx context.Context, p *online.Player, id int) error {
	g := s.manager.games.Game(id)
	if g == nil {
		return s.finishedGame(ctx, id)
	}
	if err := g.Detach(ctx, p.Name, s); !errors.Is(err, game.ErrNotPlaying) {
		return err
	}
	return nil
}

func (s *Session) syncGame(ctx context.Context, p *online.Player, id int) error {
	g, err := s.gameInProgress(id)
	if err != nil {
		return err
	}
	return endedMeanwhile(g.Sync(ctx, p.Name, s))
}

// finishedGame succeeds for a game in the history, which has ended.
func (s *Session) finishedGame(ctx context.Context, id int) error {
	if _, err := s.manager.history.ByID(ctx, id); err != nil {
		if errors.Is(err, games.ErrNotFound) {
			return failed(protocol.CodeNotFound, "No such game")
		}
		return err
	}
	return nil
}

// unobserve stops this connection observing a game. For JSON, a game that
// has ended stopped its observers already, so that succeeds too; text has
// always got NOK.
func (s *Session) unobserve(ctx context.Context, id int) error {
	err := s.manager.games.Unobserve(ctx, s, id)
	if errors.Is(err, game.ErrNotPlaying) && s.JSON() {
		return s.finishedGame(ctx, id)
	}
	return err
}
