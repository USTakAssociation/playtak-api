package legacy

import "github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"

// maxLevel is the level of text Protocol 4, the last text version. A client
// that asks for a higher version gets Protocol 4's games, not JSON 1.x's.
const maxLevel = 4

// Codec is the text protocol at one version, from the client's "Protocol"
// command (0 if it never sent one).
type Codec struct{ Version int }

var _ protocol.Codec = Codec{}

func (c Codec) Parse(line string, loggedIn bool) (protocol.Command, protocol.ID, error) {
	return Parse(line, loggedIn), "", nil
}

func (c Codec) Format(event protocol.Event) ([]string, error) { return Format(event, c.Version) }

func (c Codec) Level() int { return min(c.Version, maxLevel) }

func (c Codec) Reply(command protocol.Command, _ protocol.ID, _ protocol.Ack, err error) []string {
	return Reply(command, err)
}

// HoldsEvents is false: text replies have always come after the events.
func (c Codec) HoldsEvents() bool { return false }
