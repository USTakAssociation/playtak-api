package tak

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Move is one ply: a placement, or a stack moved in a straight line.
type Move struct {
	Square Square // the placement's square, or the square the stack leaves
	Piece  Kind   // placements only
	To     Square // stack moves only: the last square dropped on
	Drops  []int  // stack moves only: how many stones each square gets; nil for a placement
	// Flattens is set on a stack move that flattens a wall: by the engine
	// for a move it played, and by ParsePTN when the client wrote "*".
	Flattens bool
}

// IsPlacement reports whether m places a stone rather than moving a stack.
func (m Move) IsPlacement() bool { return m.Drops == nil }

// Text is the move in the text protocol's notation, which the games
// database stores too: "P A1", "P A1 W", "M A1 A3 1 2".
func (m Move) Text() string {
	if m.IsPlacement() {
		switch m.Piece {
		case Wall:
			return "P " + m.Square.String() + " W"
		case Capstone:
			return "P " + m.Square.String() + " C"
		}
		return "P " + m.Square.String()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "M %s %s", m.Square, m.To)
	for _, d := range m.Drops {
		b.WriteString(" " + strconv.Itoa(d))
	}
	return b.String()
}

// PTN is the move in PTN's full form, as the JSON protocol sends it: "a1",
// "Sa1", "Ca1", "1a1>1", "3c3>12", "1c3>1*". Count and drops are always
// written and F never is.
func (m Move) PTN() string {
	if m.IsPlacement() {
		return [...]string{"", "S", "C"}[m.Piece] + m.Square.ptn()
	}
	count := 0
	var drops strings.Builder
	for _, d := range m.Drops {
		count += d
		drops.WriteString(strconv.Itoa(d))
	}
	flatten := ""
	if m.Flattens {
		flatten = "*"
	}
	return strconv.Itoa(count) + m.Square.ptn() + direction(m.Square, m.To) + drops.String() + flatten
}

func (s Square) ptn() string { return fmt.Sprintf("%c%d", 'a'+rune(s.File), s.Rank+1) }

func direction(from, to Square) string {
	switch {
	case to.File > from.File:
		return ">"
	case to.File < from.File:
		return "<"
	case to.Rank > from.Rank:
		return "+"
	}
	return "-"
}

var (
	ptnPlacement = regexp.MustCompile(`^([FSC]?)([a-h])([1-8])$`)
	ptnStackMove = regexp.MustCompile(`^([1-8]?)([a-h])([1-8])([<>+-])([1-8]*)(\*?)$`)
)

// ErrNotPTN means a move isn't in PTN as the JSON protocol accepts it.
var ErrNotPTN = errors.New("not a PTN move")

// ParsePTN parses a move in PTN's full or short form: the count may be left
// out when it is 1, the drops when the whole count drops on one square, and
// F on a flat. Annotations, comments and wrong case are refused. It checks
// the notation only; the board and the rules are the engine's.
func ParsePTN(s string) (Move, error) {
	if m := ptnPlacement.FindStringSubmatch(s); m != nil {
		piece := map[string]Kind{"": Flat, "F": Flat, "S": Wall, "C": Capstone}[m[1]]
		return Move{Square: ptnSquare(m[2], m[3]), Piece: piece}, nil
	}
	m := ptnStackMove.FindStringSubmatch(s)
	if m == nil {
		return Move{}, ErrNotPTN
	}
	count := 1
	if m[1] != "" {
		count = int(m[1][0] - '0')
	}
	drops := []int{count}
	if m[5] != "" {
		drops = drops[:0]
		sum := 0
		for _, c := range m[5] {
			drops = append(drops, int(c-'0'))
			sum += int(c - '0')
		}
		if sum != count {
			return Move{}, fmt.Errorf("%w: the drops add up to %d, not the count %d", ErrNotPTN, sum, count)
		}
	}
	from := ptnSquare(m[2], m[3])
	step := map[string]Square{">": {1, 0}, "<": {-1, 0}, "+": {0, 1}, "-": {0, -1}}[m[4]]
	to := Square{File: from.File + step.File*len(drops), Rank: from.Rank + step.Rank*len(drops)}
	return Move{Square: from, To: to, Drops: drops, Flattens: m[6] == "*"}, nil
}

func ptnSquare(file, rank string) Square {
	return Square{File: int(file[0] - 'a'), Rank: int(rank[0] - '1')}
}
