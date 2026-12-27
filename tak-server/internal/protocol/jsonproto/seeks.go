package jsonproto

import (
	"encoding/json"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
)

// decodeID decodes a command whose one field is a positive ID.
func decodeID(name string, command func(int) protocol.Command) func(fields) (protocol.Command, error) {
	return func(f fields) (protocol.Command, error) {
		id, ok, err := f.integer(name, 1, maxInt)
		if err != nil || !ok {
			return nil, invalidField(name)
		}
		return command(id), nil
	}
}

const maxInt = 1<<31 - 1

// standardPieces are the flats and capstones per size, for a seek that
// leaves them out.
var standardPieces = map[int][2]int{3: {10, 0}, 4: {15, 0}, 5: {21, 1}, 6: {30, 1}, 7: {40, 2}, 8: {50, 2}}

// decodeCreateSeek checks every value against the spec's allowed values.
// Unlike the text protocol, it never changes one to fit.
func decodeCreateSeek(f fields) (protocol.Command, error) {
	var cmd protocol.CreateSeek
	g := &cmd.Settings
	var ok bool
	var err error
	if g.Size, ok, err = f.integer("size", 3, 8); err != nil || !ok {
		return nil, invalidField("size")
	}
	// Times are whole seconds: the server keeps seconds.
	if g.Time, ok, err = f.seconds("time", 1); err != nil || !ok {
		return nil, invalidField("time")
	}
	if g.Increment, _, err = f.seconds("increment", 0); err != nil {
		return nil, invalidField("increment")
	}
	if g.Komi, _, err = f.integer("half_komi", 0, 8); err != nil {
		return nil, invalidField("half_komi")
	}
	standard := standardPieces[g.Size]
	if g.Pieces, ok, err = f.integer("pieces", 10, 80); err != nil {
		return nil, invalidField("pieces")
	} else if !ok {
		g.Pieces = standard[0]
	}
	if g.Capstones, ok, err = f.integer("capstones", 0, 5); err != nil {
		return nil, invalidField("capstones")
	} else if !ok {
		g.Capstones = standard[1]
	}
	if g.ExtraTimeTrigger, ok, err = f.integer("extra_time_move", 1, maxInt); err != nil {
		return nil, invalidField("extra_time_move")
	}
	var hasAmount bool
	if g.ExtraTimeAmount, hasAmount, err = f.seconds("extra_time", 0); err != nil || ok != hasAmount {
		return nil, invalidField("extra_time") // sent with extra_time_move, and only then
	}
	color, err := choice(f, "color", map[string]protocol.Color{"any": protocol.AnyColor, "white": protocol.White, "black": protocol.Black})
	if err != nil {
		return nil, err
	}
	g.Color = color
	opening, err := choice(f, "opening", map[string]protocol.Opening{"swap": protocol.OpeningSwap, "double_black_stack": protocol.OpeningDoubleBlackStack})
	if err != nil {
		return nil, err
	}
	g.Opening = opening
	for _, b := range []struct {
		name string
		to   *bool
	}{{"tournament", &g.Tournament}, {"increment_scales", &g.IncrementScales}, {"one_game_per_opponent", &cmd.OneGamePerOpponent}} {
		if _, err := f.boolean(b.name, b.to); err != nil {
			return nil, err
		}
	}
	var rated bool
	if sent, err := f.boolean("rated", &rated); err != nil {
		return nil, err
	} else if sent {
		cmd.Rated = &rated
		g.Unrated = !rated
	}
	if raw, sent := f["opponent"]; sent {
		if json.Unmarshal(raw, &cmd.Opponent) != nil || cmd.Opponent == "" {
			return nil, invalidField("opponent")
		}
	}
	return cmd, nil
}

// integer reads an optional integer field and checks it is in [low, high].
// ok is false if it was left out.
func (f fields) integer(name string, low, high int) (n int, ok bool, err error) {
	raw, sent := f[name]
	if !sent {
		return 0, false, nil
	}
	var v json.Number // which would take "5", a string, too
	if len(raw) == 0 || raw[0] == '"' || json.Unmarshal(raw, &v) != nil {
		return 0, true, invalidField(name)
	}
	i, convErr := v.Int64()
	if convErr != nil || i < int64(low) || i > int64(high) {
		return 0, true, invalidField(name)
	}
	return int(i), true, nil
}

// seconds reads an optional time in milliseconds, at least low seconds, as
// whole seconds.
func (f fields) seconds(name string, low int) (int, bool, error) {
	ms, ok, err := f.integer(name, low*1000, maxInt)
	if err != nil || ms%1000 != 0 {
		return 0, ok, invalidField(name)
	}
	return ms / 1000, ok, nil
}

// boolean reads an optional boolean into to, reporting whether it was sent.
func (f fields) boolean(name string, to *bool) (bool, error) {
	raw, sent := f[name]
	if !sent {
		return false, nil
	}
	if json.Unmarshal(raw, to) != nil {
		return true, invalidField(name)
	}
	return true, nil
}

// choice reads an optional enum field; left out, it is the zero value.
func choice[T any](f fields, name string, values map[string]T) (T, error) {
	var zero T
	raw, sent := f[name]
	if !sent {
		return zero, nil
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return zero, invalidField(name)
	}
	v, known := values[s]
	if !known {
		return zero, invalidField(name)
	}
	return v, nil
}
