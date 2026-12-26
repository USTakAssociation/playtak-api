package protocol

// Codec is one wire format: it turns a client's lines into Commands and
// Events into the lines sent back. A connection uses one codec at a time.
type Codec interface {
	// Parse converts one line into a command and the id the client gave it,
	// if the format has ids. loggedIn selects which commands are available.
	// A line the format can't read gives an error to reply with instead; a
	// line that is no known command may also give a nil command.
	Parse(line string, loggedIn bool) (Command, ID, error)
	Format(event Event) ([]string, error)
	// Reply renders the answer to a command once it has run: err is nil on
	// success, otherwise an *Error. It may be no lines at all.
	Reply(command Command, id ID, ack Ack, err error) []string
	// HoldsEvents reports whether a connection's events wait while one of
	// its commands runs, so the reply comes first.
	HoldsEvents() bool
	// Level is what the client can play: text Protocol N is level N, and JSON
	// 1.m is level 4+m. A seek or game needs at least its RequiredLevel.
	Level() int
}

// ID is a command's id as the client wrote it, raw JSON such as `"r9"` or
// `5`, so it goes back exactly as it came. Empty for formats without ids.
type ID string
