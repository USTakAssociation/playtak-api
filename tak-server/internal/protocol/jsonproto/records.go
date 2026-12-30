package jsonproto

import (
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
)

// The spec's records, with their fields in the spec's order.

type player struct {
	Username string `json:"username"`
	IsBot    bool   `json:"is_bot"`
	Rating   int    `json:"rating,omitempty"` // none for guests and unrated accounts
}

// rules are the game rules a seek and a game record share.
type rules struct {
	Size            int    `json:"size"`
	Time            int    `json:"time"`
	Increment       int    `json:"increment"`
	Color           string `json:"color,omitempty"` // seeks only
	HalfKomi        int    `json:"half_komi"`
	Pieces          int    `json:"pieces"`
	Capstones       int    `json:"capstones"`
	Rated           bool   `json:"rated"`
	Tournament      bool   `json:"tournament"`
	Opening         string `json:"opening"`
	IncrementScales bool   `json:"increment_scales"`
}

type extraTime struct {
	ExtraTimeMove int  `json:"extra_time_move,omitempty"`
	ExtraTime     *int `json:"extra_time,omitempty"` // a pointer, so 0 is sent with the move
}

type seekRecord struct {
	Seek   int    `json:"seek"`
	Player player `json:"player"`
	rules
	OneGamePerOpponent bool   `json:"one_game_per_opponent"`
	Opponent           string `json:"opponent,omitempty"`
	RematchOf          int    `json:"rematch_of,omitempty"`
	extraTime
}

type gameRecord struct {
	Game  int    `json:"game"`
	White player `json:"white"`
	Black player `json:"black"`
	rules
	extraTime
}

// gameStart is game.start: a game record with the connection's color and
// the moves so far.
type gameStart struct {
	Game  int    `json:"game"`
	White player `json:"white"`
	Black player `json:"black"`
	Color string `json:"color,omitempty"` // none for an observer
	rules
	extraTime
	Moves []string `json:"moves"`
}

type gameState struct {
	Game         int    `json:"game"`
	Ply          int    `json:"ply"`
	Change       string `json:"change"`
	Last         string `json:"last,omitempty"`
	TPS          string `json:"tps"`
	Turn         string `json:"turn"`
	WhiteTime    int64  `json:"white_time"`
	BlackTime    int64  `json:"black_time"`
	ClockRunning bool   `json:"clock_running"`
	DrawOffer    string `json:"draw_offer,omitempty"`
	UndoOffer    string `json:"undo_offer,omitempty"`
}

type gameOver struct {
	Game   int    `json:"game"`
	Result string `json:"result"`
	Reason string `json:"reason"`
	Winner string `json:"winner,omitempty"` // none for a draw
}

func newGameStart(s protocol.GameSnapshot) gameStart {
	r := newGameRecord(s.Game)
	start := gameStart{Game: r.Game, White: r.White, Black: r.Black, rules: r.rules, extraTime: r.extraTime, Moves: list(s.Moves)}
	if s.Color != protocol.AnyColor {
		start.Color = colors[s.Color]
	}
	return start
}

func newGameState(s protocol.GameState) gameState {
	return gameState{
		Game: s.GameID, Ply: s.Ply, Change: string(s.Change), Last: s.Last, TPS: s.TPS, Turn: colors[s.Turn],
		WhiteTime: s.WhiteTime, BlackTime: s.BlackTime, ClockRunning: s.ClockRunning,
		DrawOffer: s.DrawOffer, UndoOffer: s.UndoOffer,
	}
}

func newSeekRecord(s protocol.Seek) seekRecord {
	r := seekRecord{
		Seek:      s.ID,
		Player:    player{Username: s.Creator, IsBot: s.Bot, Rating: s.Rating},
		rules:     newRules(s.GameSettings, !s.Unrated && !s.CreatorUnrated),
		Opponent:  s.Opponent,
		RematchOf: s.RematchOf,
		extraTime: newExtraTime(s.GameSettings),

		OneGamePerOpponent: s.OneGamePerOpponent,
	}
	r.Color = colors[s.Color]
	return r
}

func newGameRecord(g protocol.GameInfo) gameRecord {
	// A game with a guest is never rated.
	rated := !g.Unrated && !g.PlayerUnrated && !protocol.IsGuestName(g.White) && !protocol.IsGuestName(g.Black)
	return gameRecord{
		Game:      g.ID,
		White:     player{Username: g.White, IsBot: g.WhiteBot, Rating: g.WhiteRating},
		Black:     player{Username: g.Black, IsBot: g.BlackBot, Rating: g.BlackRating},
		rules:     newRules(g.GameSettings, rated),
		extraTime: newExtraTime(g.GameSettings),
	}
}

var colors = map[protocol.Color]string{protocol.AnyColor: "any", protocol.White: "white", protocol.Black: "black"}

var openings = map[protocol.Opening]string{protocol.OpeningSwap: "swap", protocol.OpeningDoubleBlackStack: "double_black_stack"}

// newRules converts settings, whose times are in seconds, to the spec's
// milliseconds.
func newRules(g protocol.GameSettings, rated bool) rules {
	return rules{
		Size: g.Size, Time: g.Time * 1000, Increment: g.Increment * 1000, HalfKomi: g.Komi,
		Pieces: g.Pieces, Capstones: g.Capstones, Rated: rated, Tournament: g.Tournament,
		Opening: openings[g.Opening], IncrementScales: g.IncrementScales,
	}
}

func newExtraTime(g protocol.GameSettings) extraTime {
	if g.ExtraTimeTrigger == 0 {
		return extraTime{}
	}
	ms := g.ExtraTimeAmount * 1000
	return extraTime{ExtraTimeMove: g.ExtraTimeTrigger, ExtraTime: &ms}
}
