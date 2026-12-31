// Package jsonproto is the JSON protocol (docs/json-protocol.md): one JSON
// object per message, commands with a "cmd" and an "id", and events with an
// "evt" and a "ts".
package jsonproto

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
)

// MaxMinor is the newest minor version of JSON v1 this server speaks.
const MaxMinor = 0

// Server is the ack's "server": this software and its release, for logs.
var Server = server()

func server() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		return "tak-server/" + info.Main.Version // stamped from git by go build
	}
	return "tak-server"
}

// Codec is the JSON protocol at version 1.Minor. Initialized is set once
// session.init has been answered; the router then swaps in a new Codec.
type Codec struct {
	Minor       int
	Initialized bool
	Now         func() time.Time // for "ts"; nil means time.Now
}

var _ protocol.Codec = Codec{}

// Level is 4+m for JSON 1.m: 1.0 can play what text Protocol 4 can.
func (c Codec) Level() int { return 4 + c.Minor }

// HoldsEvents is true: the spec's ack or error comes before the events a
// command causes.
func (c Codec) HoldsEvents() bool { return true }

// fields is a command's data, by name.
type fields map[string]json.RawMessage

// commands decodes each command the codec knows.
var commands = map[string]func(fields) (protocol.Command, error){
	"session.ping":       func(fields) (protocol.Command, error) { return protocol.Ping{}, nil },
	"session.init":       decodeInit,
	"session.login":      decodeLogin,
	"seek.list":          func(fields) (protocol.Command, error) { return protocol.ListSeeks{}, nil },
	"seek.create":        decodeCreateSeek,
	"seek.cancel":        decodeID("seek", func(id int) protocol.Command { return protocol.CancelSeek{ID: id} }),
	"seek.accept":        decodeID("seek", func(id int) protocol.Command { return protocol.AcceptSeek{ID: id} }),
	"seek.rematch":       decodeID("game", func(id int) protocol.Command { return protocol.RematchGame{GameID: id} }),
	"game.list":          func(fields) (protocol.Command, error) { return protocol.ListGames{}, nil },
	"game.attach":        decodeID("game", func(id int) protocol.Command { return protocol.AttachGame{GameID: id} }),
	"game.detach":        decodeID("game", func(id int) protocol.Command { return protocol.DetachGame{GameID: id} }),
	"game.sync":          decodeID("game", func(id int) protocol.Command { return protocol.SyncGame{GameID: id} }),
	"game.move":          decodeMove,
	"game.observe":       decodeID("game", func(id int) protocol.Command { return protocol.Observe{GameID: id} }),
	"game.unobserve":     decodeID("game", func(id int) protocol.Command { return protocol.Unobserve{GameID: id} }),
	"game.resign":        decodeID("game", func(id int) protocol.Command { return protocol.Resign{GameID: id} }),
	"game.offer_draw":    decodeID("game", func(id int) protocol.Command { return protocol.OfferDraw{GameID: id} }),
	"game.withdraw_draw": decodeID("game", func(id int) protocol.Command { return protocol.RemoveDraw{GameID: id} }),
	"game.decline_draw":  decodeID("game", func(id int) protocol.Command { return protocol.DeclineDraw{GameID: id} }),
	"game.request_undo":  decodeID("game", func(id int) protocol.Command { return protocol.RequestUndo{GameID: id} }),
	"game.withdraw_undo": decodeID("game", func(id int) protocol.Command { return protocol.RemoveUndo{GameID: id} }),
	"game.decline_undo":  decodeID("game", func(id int) protocol.Command { return protocol.DeclineUndo{GameID: id} }),
	"game.give_time":     decodeID("game", func(id int) protocol.Command { return protocol.GiveTime{GameID: id} }),
	"chat.join":          decodeRoomCommand(func(room string) protocol.Command { return protocol.JoinRoom{Room: room} }),
	"chat.leave":         decodeRoomCommand(func(room string) protocol.Command { return protocol.LeaveRoom{Room: room} }),
	"chat.send":          decodeSend,
	"chat.open":          decodeOpen,
	"admin.gag":          decodeAdmin(protocol.SudoGag),
	"admin.ungag":        decodeAdmin(protocol.SudoUngag),
	"admin.kick":         decodeAdmin(protocol.SudoKick),
	"admin.ban":          decodeBan,
	"admin.unban":        decodeAdmin(protocol.SudoUnban),
	"admin.revoke":       decodeAdmin(protocol.SudoRevoke),
	"admin.list":         decodeList,
	"admin.broadcast":    decodeBroadcast,
	"admin.set_role":     decodeSetRole,
}

func (c Codec) Parse(line string, loggedIn bool) (protocol.Command, protocol.ID, error) {
	var msg fields
	if err := json.Unmarshal([]byte(line), &msg); err != nil || msg == nil {
		return nil, "", &protocol.Error{Code: protocol.CodeInvalidJSON, Message: "Expected a JSON object"}
	}
	raw, ok := msg["id"]
	if !ok || !validID(raw) {
		return nil, "", invalidField("id")
	}
	id := protocol.ID(raw)
	var name string
	if json.Unmarshal(msg["cmd"], &name) != nil || name == "" {
		return nil, id, invalidField("cmd")
	}
	decode, ok := commands[name]
	if !ok {
		return nil, id, &protocol.Error{Code: protocol.CodeUnknownCommand, Message: "Unknown command: " + name}
	}
	if err := c.inOrder(name, loggedIn); err != nil {
		return nil, id, err
	}
	command, err := decode(msg)
	return command, id, err
}

// inOrder checks the spec's command order: session.init, then
// session.login, then anything else. session.ping works at any time.
func (c Codec) inOrder(name string, loggedIn bool) error {
	switch {
	case name == "session.ping":
		return nil
	case !c.Initialized && name != "session.init":
		return &protocol.Error{Code: protocol.CodeInitRequired, Message: "Send session.init first"}
	case c.Initialized && name == "session.init":
		return &protocol.Error{Code: protocol.CodeAlreadyInitialized, Message: "session.init was already sent"}
	case name == "session.init":
		return nil
	case loggedIn && name == "session.login":
		return &protocol.Error{Code: protocol.CodeAlreadyLoggedIn, Message: "Already logged in"}
	case !loggedIn && name != "session.login":
		return &protocol.Error{Code: protocol.CodeNotAuthenticated, Message: "Log in first"}
	}
	return nil
}

var reVersion = regexp.MustCompile(`^([0-9]{1,4})\.([0-9]{1,4})$`)

func decodeInit(f fields) (protocol.Command, error) {
	version, ok := f.text("version")
	m := reVersion.FindStringSubmatch(version)
	if !ok || m == nil {
		return nil, invalidField("version")
	}
	var cmd protocol.SessionInit
	cmd.Major, _ = strconv.Atoi(m[1]) // at most 4 digits, always fits
	cmd.Minor, _ = strconv.Atoi(m[2])
	if cmd.ClientName, ok = f.text("client_name"); !ok {
		return nil, invalidField("client_name")
	}
	if cmd.ClientVersion, ok = f.text("client_version"); !ok {
		return nil, invalidField("client_version")
	}
	return cmd, nil
}

func decodeLogin(f fields) (protocol.Command, error) {
	var sent []string
	for _, name := range []string{"token", "guest_token", "api_key"} {
		if _, ok := f[name]; ok {
			sent = append(sent, name)
		}
	}
	switch len(sent) {
	case 0:
		return nil, invalidField("token")
	case 1:
	default:
		return nil, &protocol.Error{Code: protocol.CodeInvalidField, Message: "Send only one of token, guest_token and api_key", Field: sent[1]}
	}
	value, ok := f.text(sent[0])
	if !ok {
		return nil, invalidField(sent[0])
	}
	switch sent[0] {
	case "token":
		return protocol.TokenLogin{AccessToken: value}, nil
	case "guest_token":
		return protocol.TokenLogin{GuestToken: value}, nil
	}
	return protocol.TokenLogin{APIKey: value}, nil
}

// text is the non-empty string field name.
// A line break is refused: text clients get one message per line, so it
// would let a JSON player forge server lines for them.
func (f fields) text(name string) (string, bool) {
	var s string
	if json.Unmarshal(f[name], &s) != nil || s == "" || strings.ContainsAny(s, "\r\n") {
		return "", false
	}
	return s, true
}

// validID reports whether raw is a string or a number, as ids must be.
func validID(raw json.RawMessage) bool {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return false
	}
	switch v.(type) {
	case string, float64:
		return true
	}
	return false
}

func invalidField(name string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeInvalidField, Message: "Missing or wrong field: " + name, Field: name}
}

// Format renders an event. Events with no JSON form are left out, such as
// ServerMessage: JSON shows what those lines say in its own events (a
// declined offer is a game.state). Send a Notice to reach both protocols.
func (c Codec) Format(event protocol.Event) ([]string, error) {
	switch ev := event.(type) {
	case protocol.Online:
		names := []string{} // bots left out, as in the text protocol's OnlinePlayers
		for _, p := range ev.Players {
			if !p.Bot {
				names = append(names, p.Name)
			}
		}
		return []string{c.encode("session.online", "", field{"count", len(names)}, field{"usernames", names})}, nil
	case protocol.SeekList:
		seeks := make([]seekRecord, len(ev.Seeks))
		for i, s := range ev.Seeks {
			seeks[i] = newSeekRecord(s)
		}
		return []string{c.encode("seek.list", "", field{"seeks", seeks})}, nil
	case protocol.SeekAdded:
		return []string{c.encodeRecord("seek.added", newSeekRecord(ev.Seek))}, nil
	case protocol.SeekUpdated:
		return []string{c.encodeRecord("seek.updated", newSeekRecord(ev.Seek))}, nil
	case protocol.SeekRemoved:
		return []string{c.encode("seek.removed", "", field{"seek", ev.Seek.ID})}, nil
	case protocol.GameList:
		games := make([]gameRecord, len(ev.Games))
		for i, g := range ev.Games {
			games[i] = newGameRecord(g)
		}
		return []string{c.encode("game.list", "", field{"games", games})}, nil
	case protocol.GameListAdded:
		return []string{c.encodeRecord("game.added", newGameRecord(ev.Game))}, nil
	case protocol.GameListRemoved:
		return []string{c.encode("game.removed", "", field{"game", ev.Game.ID})}, nil
	case protocol.GameSnapshot:
		return []string{c.encodeRecord("game.start", newGameStart(ev))}, nil
	case protocol.GameState:
		return []string{c.encodeRecord("game.state", newGameState(ev))}, nil
	case protocol.GameOver:
		return []string{c.encodeRecord("game.over", gameOver{ev.GameID, ev.Result, string(ev.Reason), ev.Winner})}, nil
	case protocol.PlayerAway:
		return []string{c.encode("game.player_away", "", field{"game", ev.GameID}, field{"username", ev.Name}, field{"reconnect_ms", ev.ReconnectMS})}, nil
	case protocol.PlayerBack:
		return []string{c.encode("game.player_back", "", field{"game", ev.GameID}, field{"username", ev.Name})}, nil
	case protocol.PlayerGames:
		return []string{c.encode("session.games", "", field{"games", list(ev.Games)})}, nil
	case protocol.Welcome:
		return []string{c.encode("session.welcome", "",
			field{"username", ev.Name},
			field{"roles", list(ev.Roles)},
			field{"games", list(ev.Games)},
			field{"private_rooms", chatRooms(ev.PrivateRooms)},
		)}, nil
	case protocol.Shout:
		return []string{c.encode("chat.message", "", field{"room", GlobalRoom}, field{"username", ev.From}, field{"text", ev.Text})}, nil
	case protocol.RoomShout:
		return []string{c.encode("chat.message", "", field{"room", ev.Room}, field{"username", ev.From}, field{"text", ev.Text})}, nil
	case protocol.TellReceived:
		if ev.Room == "" {
			return nil, nil
		}
		return []string{c.encode("chat.message", "", field{"room", ev.Room}, field{"username", ev.From}, field{"text", ev.Text})}, nil
	case protocol.Told:
		if ev.Room == "" {
			return nil, nil // a text player telling themself
		}
		return []string{c.encode("chat.message", "", field{"room", ev.Room}, field{"username", ev.From}, field{"text", ev.Text})}, nil
	case protocol.ChatRoom:
		return []string{c.encode("chat.room", "", field{"room", ev.Room}, field{"members", ev.Members})}, nil
	case protocol.RoomMemberJoined:
		return []string{c.encode("chat.joined", "", field{"room", ev.Room}, field{"username", ev.Name})}, nil
	case protocol.RoomMemberLeft:
		return []string{c.encode("chat.left", "", field{"room", ev.Room}, field{"username", ev.Name})}, nil
	case protocol.RawLine: // an admin's broadcast, a whole text protocol line
		return []string{c.encode("session.notice", "", field{"text", strings.TrimPrefix(ev.Text, "Message ")})}, nil
	case protocol.Notice:
		return []string{c.encode("session.notice", "", field{"text", ev.Text})}, nil
	case protocol.SessionClosed:
		f := []field{{"reason", ev.Reason}, {"message", ev.Message}}
		if ev.RetryMS > 0 {
			f = append(f, field{"retry_ms", ev.RetryMS})
		}
		return []string{c.encode("session.closed", "", f...)}, nil
	}
	return nil, nil
}

func (c Codec) Reply(command protocol.Command, id protocol.ID, ack protocol.Ack, err error) []string {
	if err == nil {
		if init, ok := command.(protocol.SessionInit); ok {
			return []string{c.encode("ack", id, field{"server", Server}, field{"version", Version(init)})}
		}
		var f []field
		if ack.Seek != 0 {
			f = append(f, field{"seek", ack.Seek})
		}
		if ack.Game != 0 {
			f = append(f, field{"game", ack.Game})
		}
		if ack.Room != "" {
			f = append(f, field{"room", ack.Room})
		}
		if ack.Usernames != nil {
			f = append(f, field{"usernames", ack.Usernames})
		}
		if ack.Changed != nil {
			f = append(f, field{"changed", *ack.Changed})
		}
		return []string{c.encode("ack", id, f...)}
	}
	var e *protocol.Error
	if !errors.As(err, &e) {
		e = &protocol.Error{Code: protocol.CodeServerError, Message: "Something failed on the server"}
	}
	f := []field{{"code", e.Code}, {"message", e.Message}}
	if e.Field != "" {
		f = append(f, field{"field", e.Field})
	}
	if e.RetryMS > 0 {
		f = append(f, field{"retry_ms", e.RetryMS})
	}
	return []string{c.encode("error", id, f...)}
}

// Version is the protocol version agreed with a client: the newest the
// server speaks with the client's major version.
func Version(init protocol.SessionInit) string {
	return "1." + strconv.Itoa(Minor(init))
}

// Minor is the agreed minor version.
func Minor(init protocol.SessionInit) int { return min(init.Minor, MaxMinor) }

// list is s, or an empty list for nil: the server never sends null.
func list[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// field is one name and value, or with no name, fields already in JSON.
type field struct {
	name  string
	value any
}

// encode writes a server message with its fields in a fixed order: evt,
// id, the data, then ts, as the spec's examples show them.
func (c Codec) encode(evt string, id protocol.ID, data ...field) string {
	var b strings.Builder
	b.WriteString(`{"evt":`)
	b.WriteString(value(evt))
	if id != "" {
		b.WriteString(`,"id":`)
		b.WriteString(string(id))
	}
	for _, f := range data {
		if f.name == "" {
			b.WriteString("," + f.value.(string))
			continue
		}
		b.WriteString(`,"` + f.name + `":`)
		b.WriteString(value(f.value))
	}
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	b.WriteString(`,"ts":`)
	b.WriteString(value(now().UnixMilli()))
	b.WriteString("}")
	return b.String()
}

// encodeRecord writes a server message whose data is record's fields, at
// the top level, in record's field order.
func (c Codec) encodeRecord(evt string, record any) string {
	inner := value(record)
	return c.encode(evt, "", field{"", inner[1 : len(inner)-1]})
}

// value is v as JSON. HTML isn't escaped: the output isn't embedded in HTML.
func value(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		panic("jsonproto: " + err.Error()) // only the codec's own values reach here
	}
	return strings.TrimSuffix(b.String(), "\n")
}
