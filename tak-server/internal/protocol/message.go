// Package protocol defines the server's internal message types. Clients speak
// a wire format (legacy text today, JSON later) that is parsed into Commands
// and rendered from Events by a format-specific package such as legacy.
package protocol

// Command is a request from a client.
type Command interface{ command() }

type (
	Quit struct{}
	Ping struct{}
	// ClientName identifies the client software, e.g. "TakWeb-16.05.26".
	ClientName struct{ Name string }
	// SetProtocol picks a text protocol version, or switches to JSON.
	SetProtocol struct {
		Version int
		JSON    bool
	}
	// SessionInit starts a JSON connection: the client's protocol version
	// and software. The router handles it, like SetProtocol.
	SessionInit struct {
		Major, Minor              int
		ClientName, ClientVersion string
	}
	// TokenLogin logs in with a token from the REST API: exactly one of an
	// access token or a guest token. JSON only.
	TokenLogin struct{ AccessToken, GuestToken, APIKey string }
	// LoginGuest logs in as a guest. A non-empty Token rejoins the same guest.
	LoginGuest struct{ Token string }
	Login      struct{ Name, Password string }
	Register   struct{ Name, Email string }
	// RegisterMalformed is a Register command whose arguments are invalid.
	RegisterMalformed struct{}
	SendResetToken    struct{ Name, Email string }
	ResetPassword     struct{ Name, Token, Password string }
	ChangePassword    struct{ Old, New string }

	// PostSeek replaces the session's seek with a new one.
	PostSeek struct {
		Settings GameSettings
		Opponent string
	}
	// CreateSeek posts one of a player's seeks, which can be several. JSON
	// only; checked by the codec, so Settings are within range. Rated says
	// whether the client chose rated, or left it to the server.
	CreateSeek struct {
		Settings           GameSettings
		Opponent           string
		OneGamePerOpponent bool
		Rated              *bool
	}
	// RematchGame offers a rematch of a finished game, with its settings
	// read from the game history. JSON only.
	RematchGame struct{ GameID int }
	// CancelSeek removes seek ID, or with ID 0, the connection's own
	// (text) seek.
	CancelSeek struct{ ID int }
	ListSeeks  struct{}
	AcceptSeek struct{ ID int }
	// Rematch offers a new game to the opponent of a finished game. If they
	// have already offered one, the client is told to accept theirs instead.
	Rematch struct {
		GameID   int
		Settings GameSettings
		Opponent string
	}
)

func (Quit) command()              {}
func (Ping) command()              {}
func (ClientName) command()        {}
func (SetProtocol) command()       {}
func (SessionInit) command()       {}
func (TokenLogin) command()        {}
func (LoginGuest) command()        {}
func (Login) command()             {}
func (Register) command()          {}
func (RegisterMalformed) command() {}
func (SendResetToken) command()    {}
func (ResetPassword) command()     {}
func (ChangePassword) command()    {}
func (PostSeek) command()          {}
func (CreateSeek) command()        {}
func (RematchGame) command()       {}
func (CancelSeek) command()        {}
func (ListSeeks) command()         {}
func (AcceptSeek) command()        {}
func (Rematch) command()           {}

// Event is a message to a client.
type Event interface{ event() }

// OnlinePlayer is one player in the online list.
type OnlinePlayer struct {
	Name string
	Bot  bool
}

// Ack is what a command's reply carries besides success: the seek or game
// it made, or zero.
type Ack struct {
	Seek, Game int
	Room       string   // chat.open: the private room
	Usernames  []string // admin.list, sent when not nil
	Changed    *bool    // admin.set_role
}

type (
	// Greeting is sent when a connection opens.
	Greeting struct{}
	OK       struct{}
	NOK      struct{}
	LoggedIn struct{ Name string }
	// IsMod tells a just-logged-in moderator or admin about their role.
	IsMod       struct{}
	AuthFailure struct{}
	// Online is everyone online, guests and bots included, by name.
	Online struct{ Players []OnlinePlayer }
	// ServerMessage is a notice shown to the user.
	ServerMessage struct{ Text string }
	// Notice is an announcement to everyone: Message for text,
	// session.notice for JSON.
	Notice struct{ Text string }
	Shout  struct{ From, Text string }
	// RoomJoined confirms JoinRoom.
	RoomJoined struct{ Room string }
	RoomShout  struct{ Room, From, Text string }
	// RoomMemberJoined and RoomMemberLeft tell a room's members who came
	// and went. JSON only: text has just RoomJoined, for the joiner.
	RoomMemberJoined struct{ Room, Name string }
	RoomMemberLeft   struct{ Room, Name string }
	// TellReceived is a private message in Room, from From; Told is the
	// sender's copy, on all of the sender's connections. Room is "" for a
	// text player telling themself, which isn't a room.
	TellReceived struct{ Room, From, Text string }
	Told         struct{ Room, From, To, Text string }
	// ChatRoom is a private room, sent to both players when it is created.
	ChatRoom struct {
		Room    string
		Members []string
	}
	// RawLine is sent to the client exactly as given. Only admins' sudo
	// broadcast uses it.
	RawLine             struct{ Text string }
	Registered          struct{ Name string }
	RegistrationFailed  struct{ Reason RegistrationError }
	ResetTokenSent      struct{}
	ResetTokenFailed    struct{ Reason ResetTokenError }
	PasswordReset       struct{}
	PasswordResetFailed struct{ Reason ResetPasswordError }
	PasswordChanged     struct{}
	WrongPassword       struct{}
	// SeekList is every open seek the client can play.
	SeekList  struct{ Seeks []Seek }
	SeekAdded struct{ Seek Seek }
	// SeekUpdated is a changed open seek, e.g. a refreshed rating.
	SeekUpdated struct{ Seek Seek }
	SeekRemoved struct{ Seek Seek }
	// AcceptRematch tells a client its opponent already offered a rematch,
	// as seek SeekID, which the client should accept.
	AcceptRematch      struct{ SeekID int }
	RematchSeekCreated struct{ SeekID int }
	// Welcome is a JSON login's first event: who the session is, and the
	// player's games in progress.
	Welcome struct {
		Name  string
		Roles []string // any of "mod", "admin", "bot"
		Games []int
		// PrivateRooms are the player's private rooms.
		PrivateRooms []ChatRoom
	}
	// SessionClosed is a JSON connection's last message, saying why the
	// server is closing it. Reason is the spec's name for it.
	SessionClosed struct {
		Reason  string
		Message string
		RetryMS int64
	}
)

func (SessionClosed) event() {}
func (Welcome) event()       {}

func (Greeting) event()            {}
func (OK) event()                  {}
func (NOK) event()                 {}
func (LoggedIn) event()            {}
func (IsMod) event()               {}
func (AuthFailure) event()         {}
func (Online) event()              {}
func (ServerMessage) event()       {}
func (Notice) event()              {}
func (Shout) event()               {}
func (RoomJoined) event()          {}
func (RoomShout) event()           {}
func (RoomMemberJoined) event()    {}
func (RoomMemberLeft) event()      {}
func (TellReceived) event()        {}
func (Told) event()                {}
func (ChatRoom) event()            {}
func (RawLine) event()             {}
func (Registered) event()          {}
func (RegistrationFailed) event()  {}
func (ResetTokenSent) event()      {}
func (ResetTokenFailed) event()    {}
func (PasswordReset) event()       {}
func (PasswordResetFailed) event() {}
func (PasswordChanged) event()     {}
func (WrongPassword) event()       {}
func (SeekList) event()            {}
func (SeekAdded) event()           {}
func (SeekUpdated) event()         {}
func (SeekRemoved) event()         {}
func (AcceptRematch) event()       {}
func (RematchSeekCreated) event()  {}

type RegistrationError int

const (
	RegistrationMalformed RegistrationError = iota
	RegistrationGuestName
	RegistrationNameTaken
	RegistrationServerError
	RegistrationRateLimited
)

type ResetTokenError int

const (
	ResetTokenBadNameOrEmail ResetTokenError = iota
	ResetTokenRateLimited
)

type ResetPasswordError int

const (
	ResetPasswordWrongToken ResetPasswordError = iota
)
