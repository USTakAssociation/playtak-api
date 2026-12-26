package protocol

// Code is a stable error code from the JSON protocol spec (section 10).
// Clients write their code against it; the message can change.
type Code string

const (
	CodeInvalidJSON          Code = "INVALID_JSON"
	CodeUnknownCommand       Code = "UNKNOWN_COMMAND"
	CodeInvalidField         Code = "INVALID_FIELD"
	CodeUnsupportedVersion   Code = "UNSUPPORTED_VERSION"
	CodeInitRequired         Code = "INIT_REQUIRED"
	CodeAlreadyInitialized   Code = "ALREADY_INITIALIZED"
	CodeNotAuthenticated     Code = "NOT_AUTHENTICATED"
	CodeAlreadyLoggedIn      Code = "ALREADY_LOGGED_IN"
	CodeAuthFailed           Code = "AUTH_FAILED"
	CodeRateLimited          Code = "RATE_LIMITED"
	CodeNotFound             Code = "NOT_FOUND"
	CodeNotOnline            Code = "NOT_ONLINE"
	CodeNotInGame            Code = "NOT_IN_GAME"
	CodeAlreadyPlaying       Code = "ALREADY_PLAYING"
	CodeNotYourTurn          Code = "NOT_YOUR_TURN"
	CodeIllegalMove          Code = "ILLEGAL_MOVE"
	CodeNothingToUndo        Code = "NOTHING_TO_UNDO"
	CodeNoOpenOffer          Code = "NO_OPEN_OFFER"
	CodeClockNotStarted      Code = "CLOCK_NOT_STARTED"
	CodeCooldown             Code = "COOLDOWN"
	CodeNotInRoom            Code = "NOT_IN_ROOM"
	CodePermissionDenied     Code = "PERMISSION_DENIED"
	CodeTournamentInProgress Code = "TOURNAMENT_IN_PROGRESS"
	CodeGamesInProgress      Code = "GAMES_IN_PROGRESS"
	CodeGameNotAttached      Code = "GAME_NOT_ATTACHED"
	CodeTimeout              Code = "TIMEOUT"
	CodeServerError          Code = "SERVER_ERROR"
)

// Error is a command's failure, as a codec renders it: JSON sends it as an
// error event, and the text protocol as whatever line that command has
// always failed with.
type Error struct {
	Code    Code
	Message string // for people; the text protocol shows some of these as is
	Field   string // with CodeInvalidField
	RetryMS int64  // with CodeRateLimited and CodeCooldown
}

func (e *Error) Error() string { return string(e.Code) + ": " + e.Message }
