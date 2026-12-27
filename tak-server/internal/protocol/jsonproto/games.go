package jsonproto

import (
	"encoding/json"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/tak"
)

// decodeMove turns game.move's PTN into the text protocol's move commands,
// which the session already plays. Bad notation is INVALID_FIELD; a move
// the board doesn't allow is the game's to refuse.
func decodeMove(f fields) (protocol.Command, error) {
	id, ok, err := f.integer("game", 1, maxInt)
	if err != nil || !ok {
		return nil, invalidField("game")
	}
	var ptn string
	if json.Unmarshal(f["move"], &ptn) != nil {
		return nil, invalidField("move")
	}
	m, err := tak.ParsePTN(ptn)
	if err != nil {
		return nil, invalidField("move")
	}
	if m.IsPlacement() {
		return protocol.PlaceStone{GameID: id, Square: m.Square.String(), Wall: m.Piece == tak.Wall, Capstone: m.Piece == tak.Capstone}, nil
	}
	return protocol.MoveStack{GameID: id, From: m.Square.String(), To: m.To.String(), Drops: m.Drops, Flattens: m.Flattens}, nil
}
