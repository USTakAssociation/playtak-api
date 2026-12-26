package tak

import (
	"errors"
	"slices"
	"testing"
)

// The full form parses to a move that writes it back unchanged, in both
// notations.
func TestPTNRoundTrip(t *testing.T) {
	tests := []struct{ ptn, text string }{
		{"a1", "P A1"},
		{"Sa1", "P A1 W"},
		{"Ch8", "P H8 C"},
		{"1a1>1", "M A1 B1 1"},
		{"1a2+1", "M A2 A3 1"},
		{"1b2-1", "M B2 B1 1"},
		{"1b2<1", "M B2 A2 1"},
		{"3c3>3", "M C3 D3 3"},
		{"3c3>12", "M C3 E3 1 2"},
		{"6a1+111111", "M A1 A7 1 1 1 1 1 1"},
		{"1c3>1*", "M C3 D3 1"},
	}
	for _, tt := range tests {
		m, err := ParsePTN(tt.ptn)
		if err != nil {
			t.Errorf("%s: %v", tt.ptn, err)
			continue
		}
		if got := m.PTN(); got != tt.ptn {
			t.Errorf("%s writes back as %s", tt.ptn, got)
		}
		if got := m.Text(); got != tt.text {
			t.Errorf("%s is %q in text, want %q", tt.ptn, got, tt.text)
		}
	}
}

// The short forms the server accepts, and the full form it sends back.
func TestPTNShortForms(t *testing.T) {
	tests := []struct{ short, full string }{
		{"Fa1", "a1"},
		{"a1>", "1a1>1"},
		{"3c3>", "3c3>3"},
		{"a1>1", "1a1>1"},
	}
	for _, tt := range tests {
		m, err := ParsePTN(tt.short)
		if err != nil {
			t.Errorf("%s: %v", tt.short, err)
			continue
		}
		if got := m.PTN(); got != tt.full {
			t.Errorf("%s is %s in full, want %s", tt.short, got, tt.full)
		}
	}
}

func TestPTNRefused(t *testing.T) {
	for _, s := range []string{
		"", "A1", "sa1", "fa1", "a1'", "a1!", "Sa1?", "a1''", "a1 {comment}", "3C3>12", "i1", "a9", "a0",
		"9a1>9", "2a1>3", "a1>12", "a1x", "a1>>", "1a1", "Fa1>", " a1", "a1 ",
	} {
		if _, err := ParsePTN(s); !errors.Is(err, ErrNotPTN) {
			t.Errorf("%q: %v, want ErrNotPTN", s, err)
		}
	}
}

// The engine marks a move that flattens a wall, so it gets its "*".
func TestPlayedMovesInPTN(t *testing.T) {
	g := New(std5)
	play(t, g, "P A1", "P E5", "P B2 C", "P C2 W", "M B2 C2 1") // the capstone flattens the wall
	var got []string
	for _, m := range g.Moves() {
		got = append(got, m.PTN())
	}
	if want := []string{"a1", "e5", "Cb2", "Sc2", "1b2>1*"}; !slices.Equal(got, want) {
		t.Errorf("moves %q, want %q", got, want)
	}
}
