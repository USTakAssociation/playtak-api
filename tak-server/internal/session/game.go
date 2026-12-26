package session

import (
	"context"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/game"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/online"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/tak"
)

// gameFor returns the game with id if p is playing in it, else nil.
func (s *Session) gameFor(p *online.Player, id int) *game.Game {
	g := s.manager.games.ForPlayer(p.Name)
	if g == nil || g.ID() != id {
		return nil
	}
	return g
}

// notInGame refuses a command for a game the player isn't playing.
var notInGame = failed(protocol.CodeNotInGame, "You are not playing in that game")

// inGame runs an action in p's game id. Any error the game gives that isn't
// one of its own is a rule the action broke.
func (s *Session) inGame(p *online.Player, id int, action func(*game.Game) error) error {
	g := s.gameFor(p, id)
	if g == nil {
		return notInGame
	}
	err := action(g)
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
	return s.inGame(player, command.GameID, func(g *game.Game) error { return g.Place(ctx, player.Name, command.Square, kind) })
}

func (s *Session) showGame(ctx context.Context, player *online.Player, command protocol.ShowGame) error {
	g := s.gameFor(player, command.GameID)
	if g == nil {
		return notInGame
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
		return notInGame
	}
	stack, err := g.SquareString(ctx, player.Name, command.Square)
	if err != nil {
		return err
	}
	s.Send(protocol.SquareShown{GameID: command.GameID, Stack: stack})
	return nil
}
