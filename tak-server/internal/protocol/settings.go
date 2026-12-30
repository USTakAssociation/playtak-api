package protocol

import "strings"

// Color is the side a seek's creator will play.
type Color int

const (
	AnyColor Color = iota
	White
	Black
)

// Opening is the first-move variant.
type Opening int

const (
	OpeningSwap             Opening = 0
	OpeningDoubleBlackStack Opening = 1
)

// PTN returns the opening's PTN Ninja tag value, as stored in the games DB.
func (o Opening) PTN() string {
	if o == OpeningDoubleBlackStack {
		return "double black stack"
	}
	return "swap"
}

// GameSettings are the rules and clock a seek offers and a game is played with.
// Times are in seconds; Komi is in half-flats.
type GameSettings struct {
	Size             int
	Time             int
	Increment        int
	IncrementScales  bool // increment multiplied by the mover's move number
	Color            Color
	Komi             int
	Pieces           int
	Capstones        int
	Unrated          bool
	Tournament       bool
	ExtraTimeTrigger int // move number at which ExtraTimeAmount is added
	ExtraTimeAmount  int
	Opening          Opening
}

// RequiredLevel is the lowest level (see Codec) that can play, watch or
// list a game with these settings without its board going out of sync with
// the server's.
//
// Only settings that change how moves map onto the board count. A
// non-swap opening does (its first move looks like an ordinary placement,
// so a client that isn't told about it renders the wrong position). Clock
// settings such as IncrementScales don't: the server sends absolute clock
// values after every move, so an older client corrects itself.
func (g GameSettings) RequiredLevel() int {
	if g.Opening != OpeningSwap {
		return 4
	}
	return 0
}

// StandardPieces are the flat stones and capstones per player for each
// board size.
var StandardPieces = map[int]struct{ Pieces, Capstones int }{
	3: {10, 0}, 4: {15, 0}, 5: {21, 1}, 6: {30, 1}, 7: {40, 2}, 8: {50, 2},
}

// Seek is an open offer to play, as shown to clients.
type Seek struct {
	ID      int
	Creator string
	Bot     bool // the creator is a bot account
	Rating  int  // the creator's, when posted; 0 for none (guests, unrated)
	// CreatorUnrated: the creator's games aren't rated, whatever the seek
	// asks. Shown only to JSON clients, as the text protocol never did.
	CreatorUnrated bool
	Opponent       string // only this player may accept; empty for anyone
	// RematchOf is the finished game this seek offers a rematch of, 0 if none.
	RematchOf int
	// OneGamePerOpponent refuses an acceptor already playing the creator.
	OneGamePerOpponent bool
	GameSettings
}

// GuestPrefix starts every guest's name. Registered names can't contain
// "guest", so the name alone tells a guest.
const GuestPrefix = "Guest"

// IsGuestName reports whether name is a guest's.
func IsGuestName(name string) bool { return strings.HasPrefix(name, GuestPrefix) }
