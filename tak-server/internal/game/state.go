package game

import (
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/tak"
)

// sendState tells both players and the observers the game's whole live
// state after change. It runs on the game's goroutine.
func (g *Game) sendState(change protocol.StateChange) { g.sendAll(g.state(change)) }

func (g *Game) state(change protocol.StateChange) protocol.GameState {
	turn := g.engine.Turn()
	// Read, not synced: an extra sync would round the clock off differently
	// from the text protocol's Time events.
	left := g.clock.remaining
	if g.clock.started {
		left[turn] -= g.manager.now().Sub(g.clock.last).Milliseconds()
	}
	s := protocol.GameState{
		GameID:    g.info.ID,
		Ply:       g.engine.Ply(),
		Change:    change,
		TPS:       g.engine.TPS(),
		Turn:      protocolColor(turn),
		WhiteTime: left[tak.White],
		BlackTime: left[tak.Black],
		// Stopped by a move that ended the game, though over isn't set yet.
		ClockRunning: g.clock.started && g.engine.Result() == tak.None,
	}
	if change == protocol.ChangeMove {
		moves := g.engine.Moves()
		s.Last = moves[len(moves)-1].PTN()
	}
	for c, seat := range g.seats {
		if g.drawOffered[c] {
			s.DrawOffer = seat.name
		}
		if g.undoAsked[c] {
			s.UndoOffer = seat.name
		}
	}
	return s
}

// snapshot is the game so far for a connection that starts following it,
// playing color (AnyColor for an observer). A state with ChangeSync goes
// after it. It runs on the game's goroutine.
func (g *Game) snapshot(color protocol.Color) protocol.GameSnapshot {
	moves := g.engine.Moves()
	ptn := make([]string, len(moves))
	for i, m := range moves {
		ptn[i] = m.PTN()
	}
	return protocol.GameSnapshot{Game: g.info, Color: color, Moves: ptn}
}
