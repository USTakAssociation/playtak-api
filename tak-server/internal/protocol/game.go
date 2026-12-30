package protocol

// Game commands. Squares are written as on the wire, e.g. "A1".
type (
	PlaceStone struct {
		GameID   int
		Square   string
		Capstone bool
		Wall     bool
	}
	MoveStack struct {
		GameID   int
		From, To string
		Drops    []int
		Flattens bool // JSON only: the client wrote "*", so it must flatten a wall
	}
	Resign     struct{ GameID int }
	ShowGame   struct{ GameID int }
	ShowSquare struct {
		GameID int
		Square string
	}
	ListGames struct{}

	// Undo and draw: the second player to ask agrees to the first's request.
	RequestUndo struct{ GameID int }
	RemoveUndo  struct{ GameID int }
	OfferDraw   struct{ GameID int }
	RemoveDraw  struct{ GameID int }
	// DeclineDraw and DeclineUndo turn down the opponent's offer. JSON only.
	DeclineDraw struct{ GameID int }
	DeclineUndo struct{ GameID int }
	// GiveTime adds a fixed amount to the opponent's clock.
	GiveTime struct{ GameID int }

	// Observe and Unobserve start and stop watching another game.
	Observe   struct{ GameID int }
	Unobserve struct{ GameID int }

	// AttachGame and DetachGame start and stop a JSON connection getting
	// one of its player's games; SyncGame sends a game so far again.
	AttachGame struct{ GameID int }
	DetachGame struct{ GameID int }
	SyncGame   struct{ GameID int }
)

func (PlaceStone) command()  {}
func (MoveStack) command()   {}
func (Resign) command()      {}
func (ShowGame) command()    {}
func (ShowSquare) command()  {}
func (ListGames) command()   {}
func (RequestUndo) command() {}
func (RemoveUndo) command()  {}
func (OfferDraw) command()   {}
func (RemoveDraw) command()  {}
func (DeclineDraw) command() {}
func (DeclineUndo) command() {}
func (GiveTime) command()    {}
func (Observe) command()     {}
func (Unobserve) command()   {}
func (AttachGame) command()  {}
func (DetachGame) command()  {}
func (SyncGame) command()    {}

// GameInfo describes a game in progress, as shown in the game list and at
// the start of a game.
type GameInfo struct {
	ID                       int
	White, Black             string
	WhiteBot, BlackBot       bool
	WhiteRating, BlackRating int // at the start; 0 for none (guests, unrated)
	// PlayerUnrated: a player's games aren't rated, so this one isn't
	// either. Shown only to JSON clients, as the text protocol never did.
	PlayerUnrated bool
	GameSettings
}

// Bot reports whether either player is a bot account.
func (g GameInfo) Bot() bool { return g.WhiteBot || g.BlackBot }

// Game events.
type (
	// GameStarted tells a player their game has started, or resumed after
	// reconnecting. Color is the side they play.
	GameStarted struct {
		Game  GameInfo
		Color Color
	}
	// MovePlayed is a move in protocol notation, e.g. "P A1 C".
	MovePlayed struct {
		GameID int
		Move   string
	}
	// GameTime is both players' remaining time in milliseconds.
	GameTime struct {
		GameID       int
		White, Black int64
	}
	// GameOver is the end of a game.
	GameOver struct {
		GameID int
		Result string // e.g. "R-0", "1/2-1/2"
		Reason EndReason
		Winner string // the winner's username; "" for a draw
		// Quitter is the player who left and didn't come back in time, if
		// that's how it ended. The text protocol says so instead of the
		// result.
		Quitter string
	}
	// GameState is the whole live state of a game in progress, sent after
	// every change. The text protocol ignores it; it has its own events.
	GameState struct {
		GameID       int
		Ply          int
		Change       StateChange
		Last         string // the move just played, in PTN, with ChangeMove
		TPS          string
		Turn         Color
		WhiteTime    int64 // ms left
		BlackTime    int64
		ClockRunning bool   // whether the side to move's clock is counting down
		DrawOffer    string // the username with an open draw offer, if any
		UndoOffer    string // the username with an open undo request, if any
	}
	// GameSnapshot is a game's details and every move so far, for a
	// connection that starts following it. A GameState follows it.
	GameSnapshot struct {
		Game  GameInfo
		Color Color    // the side the connection plays; AnyColor for an observer
		Moves []string // in PTN
	}
	// GameList is every game in progress the client can display.
	GameList        struct{ Games []GameInfo }
	GameListAdded   struct{ Game GameInfo }
	GameListRemoved struct{ Game GameInfo }
	// PositionShown is the position in TPS.
	PositionShown struct {
		GameID int
		TPS    string
	}
	// SquareShown is one square's stack, e.g. "[F, f]".
	SquareShown struct {
		GameID int
		Stack  string
	}
	// UndoRequested and DrawOffered tell a player their opponent asked;
	// UndoRemoved and DrawRemoved that the request was withdrawn.
	UndoRequested struct{ GameID int }
	UndoRemoved   struct{ GameID int }
	DrawOffered   struct{ GameID int }
	DrawRemoved   struct{ GameID int }
	// Undone means both players agreed and the last ply was taken back.
	Undone struct{ GameID int }
	// GameObserved starts an observer's view of a game; the moves so far
	// and the clock follow.
	GameObserved struct{ Game GameInfo }
	// TimeGiven means To was given Millis of extra time by their opponent.
	TimeGiven struct {
		GameID int
		To     Color
		Millis int64
	}
	// PlayerAway means Name has no connection attached to the game, and
	// loses unless one attaches within ReconnectMS.
	PlayerAway struct {
		GameID      int
		Name        string
		ReconnectMS int64
	}
	// PlayerBack means Name has a connection attached to the game again.
	PlayerBack struct {
		GameID int
		Name   string
	}
	// PlayerGames is the player's games in progress, sent to all their
	// connections when one starts or ends.
	PlayerGames struct{ Games []int }
)

func (GameStarted) event()     {}
func (MovePlayed) event()      {}
func (GameTime) event()        {}
func (GameOver) event()        {}
func (GameState) event()       {}
func (GameSnapshot) event()    {}
func (GameList) event()        {}
func (GameListAdded) event()   {}
func (GameListRemoved) event() {}
func (PositionShown) event()   {}
func (SquareShown) event()     {}
func (UndoRequested) event()   {}
func (UndoRemoved) event()     {}
func (DrawOffered) event()     {}
func (DrawRemoved) event()     {}
func (Undone) event()          {}
func (TimeGiven) event()       {}
func (GameObserved) event()    {}
func (PlayerAway) event()      {}
func (PlayerBack) event()      {}
func (PlayerGames) event()     {}

// EndReason is why a game ended.
type EndReason string

const (
	ReasonRoad       EndReason = "road"
	ReasonFlats      EndReason = "flats" // the flat count decided it, or tied
	ReasonResign     EndReason = "resign"
	ReasonTime       EndReason = "time"
	ReasonAbandon    EndReason = "abandon" // left and didn't return, or a bot's opponent never moved
	ReasonAgreement  EndReason = "agreement"
	ReasonNoProgress EndReason = "no_progress" // 50 plies with no placement and no wall flattened
	ReasonBan        EndReason = "ban"
)

// StateChange is what a GameState reports changed.
type StateChange string

const (
	ChangeMove      StateChange = "move"
	ChangeUndo      StateChange = "undo"
	ChangeDrawOffer StateChange = "draw_offer" // made, withdrawn or declined
	ChangeUndoOffer StateChange = "undo_offer" // made, withdrawn or declined
	ChangeTimeGiven StateChange = "time_given"
	ChangeSync      StateChange = "sync" // nothing changed: the state after a snapshot
)
