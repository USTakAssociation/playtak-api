package game

import (
	"context"
	"errors"
	"time"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/online"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/tak"
)

// ErrNotAttached means the connection isn't attached to the game.
var ErrNotAttached = errors.New("not attached to this game")

// isJSON reports whether c is a JSON connection. A JSON connection follows
// a game it started or attached to; text ones are attached at the start
// and on login.
func isJSON(c any) bool {
	j, ok := c.(interface{ JSON() bool })
	return ok && j.JSON()
}

// present reports whether the player in seat c is following the game: a
// connection is attached, or a text connection is online, which attaches
// itself on login. It runs on the game's goroutine.
func (g *Game) present(c tak.Color) bool {
	s := g.seats[c]
	if len(s.attached) > 0 {
		return true
	}
	if p := g.manager.players.Lookup(s.name); p != nil {
		for _, client := range p.Clients() {
			if !isJSON(client) {
				return true
			}
		}
	}
	return false
}

// Attach starts sending the game's events to l, a connection of the named
// player, after the game so far. A player who was away is back.
func (g *Game) Attach(ctx context.Context, name string, l Listener) error {
	var result error
	err := g.do(ctx, func() {
		color, ok := g.colorOf(name)
		if !ok {
			result = ErrNotPlaying
			return
		}
		g.seats[color].attached[l] = struct{}{}
		g.sendStart(l, protocolColor(color))
		g.back(color)
	})
	if err != nil {
		return err
	}
	return result
}

// Detach stops sending the game's events to l, a connection of the named
// player, and returns ErrNotAttached if it wasn't attached. Either way, if
// no connection of the player is left following the game, they're away:
// a connection closing before it attached counts too.
func (g *Game) Detach(ctx context.Context, name string, l Listener) error {
	result := ErrNotAttached
	err := g.do(ctx, func() {
		color, ok := g.colorOf(name)
		if !ok {
			return
		}
		if _, ok := g.seats[color].attached[l]; ok {
			delete(g.seats[color].attached, l)
			result = nil
		}
		g.away(color)
	})
	if err != nil {
		return err
	}
	return result
}

// Sync sends l the game so far, as attaching does, with the named player's
// color if they play in it.
func (g *Game) Sync(ctx context.Context, name string, l Listener) error {
	return g.do(ctx, func() {
		color := protocol.AnyColor
		if c, ok := g.colorOf(name); ok {
			color = protocolColor(c)
		}
		g.sendStart(l, color)
	})
}

// sendStart sends l the game's details and moves, then its state.
func (g *Game) sendStart(l Listener, color protocol.Color) {
	l.Send(g.snapshot(color))
	l.Send(g.state(protocol.ChangeSync))
}

// away starts the reconnect window for the player in seat color, unless
// they're still following the game or already away. If they don't return
// within it, they lose. It runs on the game's goroutine.
func (g *Game) away(color tak.Color) {
	seat := g.seats[color]
	if !seat.connected || g.present(color) {
		return
	}
	seat.connected = false
	seat.away++
	away := seat.away

	window := g.manager.config.ReconnectTimeout
	if g.info.Tournament {
		window = g.manager.config.TournamentReconnectTimeout
	}
	// On their own turn their clock is running too, so they may have
	// less time than the window; say whichever is sooner.
	left := window.Truncate(time.Second).Milliseconds() // the text protocol always said whole seconds
	if g.engine.Turn() == color && g.clock.started {
		g.clock.sync(color, g.manager.now())
		left = min(left, max(g.clock.remaining[color], 0))
	}
	event := protocol.PlayerAway{GameID: g.info.ID, Name: seat.name, ReconnectMS: left}
	g.send(color.Opponent(), event)
	g.sendObservers(event)

	g.manager.afterFunc(window, func() {
		g.post(func() {
			if !seat.connected && seat.away == away {
				g.end(tak.Win(color.Opponent()), protocol.ReasonAbandon, seat.name)
			}
		})
	})
}

// back ends an away player's reconnect window and tells the others. It runs
// on the game's goroutine.
func (g *Game) back(color tak.Color) {
	if s := g.seats[color]; !s.connected {
		s.connected = true
		s.away++ // cancels the pending abandon
		g.sendBack(color)
	}
}

func (g *Game) sendBack(color tak.Color) {
	event := protocol.PlayerBack{GameID: g.info.ID, Name: g.seats[color].name}
	g.send(color.Opponent(), event)
	g.sendObservers(event)
}

// Reconnected attaches a player's new text connection and replays the game
// to it: the start message, every move, the clock and a notice. Their
// opponent is told.
func (g *Game) Reconnected(ctx context.Context, player *online.Player, to Listener) error {
	return g.do(ctx, func() {
		color, ok := g.colorOf(player.Name)
		if !ok {
			return
		}
		s := g.seats[color]
		s.player = player
		s.attached[to] = struct{}{}
		s.connected = true
		s.away++ // cancels any pending abandon

		to.Send(protocol.GameStarted{Game: g.info, Color: protocolColor(color)})
		for _, m := range g.engine.Moves() {
			to.Send(protocol.MovePlayed{GameID: g.info.ID, Move: m.Text()})
		}
		g.clock.sync(g.engine.Turn(), g.manager.now())
		to.Send(g.clock.event(g.info.ID))
		to.Send(protocol.ServerMessage{Text: "Your game is resumed"})
		// Requests still waiting for this player's answer.
		opponent := color.Opponent()
		if g.drawOffered[opponent] {
			to.Send(protocol.DrawOffered{GameID: g.info.ID})
		}
		if g.undoAsked[opponent] {
			to.Send(protocol.UndoRequested{GameID: g.info.ID})
		}
		// Sent even if they weren't away, as the text protocol always has.
		g.sendBack(color)
	})
}
