package protocol

// Codec is one wire format: it turns a client's lines into Commands and
// Events into the lines sent back. A connection uses one codec at a time.
type Codec interface {
	// Parse converts one line into a command. loggedIn selects which
	// commands are available. It returns nil for a line that isn't a command.
	Parse(line string, loggedIn bool) Command
	Format(event Event) ([]string, error)
	// Reply renders the answer to command once it has run: err is nil on
	// success, otherwise an *Error. It may be no lines at all.
	Reply(command Command, err error) []string
	// Level is what the client can play: text Protocol N is level N, and JSON
	// 1.m is level 4+m. A seek or game needs at least its RequiredLevel.
	Level() int
}
