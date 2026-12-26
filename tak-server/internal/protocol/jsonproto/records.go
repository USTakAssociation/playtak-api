package jsonproto

import (
	"strings"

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
	ExtraTimeMove int `json:"extra_time_move,omitempty"`
	ExtraTime     int `json:"extra_time,omitempty"`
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

func newSeekRecord(s protocol.Seek) seekRecord {
	r := seekRecord{
		Seek:      s.ID,
		Player:    player{Username: s.Creator, IsBot: s.Bot, Rating: s.Rating},
		rules:     newRules(s.GameSettings, !s.Unrated),
		Opponent:  s.Opponent,
		RematchOf: s.RematchOf,
		extraTime: newExtraTime(s.GameSettings),
	}
	r.Color = colors[s.Color]
	return r
}

func newGameRecord(g protocol.GameInfo) gameRecord {
	// A game with a guest is never rated. Registered names can't contain
	// "guest", so the name tells.
	rated := !g.Unrated && !isGuest(g.White) && !isGuest(g.Black)
	return gameRecord{
		Game:      g.ID,
		White:     player{Username: g.White, IsBot: g.WhiteBot, Rating: g.WhiteRating},
		Black:     player{Username: g.Black, IsBot: g.BlackBot, Rating: g.BlackRating},
		rules:     newRules(g.GameSettings, rated),
		extraTime: newExtraTime(g.GameSettings),
	}
}

func isGuest(name string) bool { return strings.HasPrefix(name, "Guest") }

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
	return extraTime{ExtraTimeMove: g.ExtraTimeTrigger, ExtraTime: g.ExtraTimeAmount * 1000}
}
