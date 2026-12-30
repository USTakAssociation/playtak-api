package jsonproto

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/chat"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
)

// GlobalRoom is the room everyone is in: today's shouts.
const GlobalRoom = "global"

const maxRoomName = 64

// room reads a room name: 1 to 64 characters with no spaces.
func (f fields) room() (string, error) {
	room, ok := f.text("room")
	if !ok || utf8.RuneCountInString(room) > maxRoomName || strings.ContainsFunc(room, unicode.IsSpace) {
		return "", invalidField("room")
	}
	return room, nil
}

func decodeRoomCommand(command func(room string) protocol.Command) func(fields) (protocol.Command, error) {
	return func(f fields) (protocol.Command, error) {
		room, err := f.room()
		if err != nil {
			return nil, err
		}
		return command(room), nil
	}
}

// decodeSend refuses a message over 256 characters, which the text
// protocol cuts instead.
func decodeSend(f fields) (protocol.Command, error) {
	room, err := f.room()
	if err != nil {
		return nil, err
	}
	text, ok := f.text("text")
	if !ok || utf8.RuneCountInString(text) > chat.MaxMessage {
		return nil, invalidField("text")
	}
	return protocol.PostRoomShout{Room: room, Text: text}, nil
}

func decodeOpen(f fields) (protocol.Command, error) {
	name, ok := f.text("username")
	if !ok {
		return nil, invalidField("username")
	}
	return protocol.OpenPrivate{Name: name}, nil
}

// chatRoom is a private room in session.welcome.
type chatRoom struct {
	Room    string   `json:"room"`
	Members []string `json:"members"`
}

func chatRooms(rooms []protocol.ChatRoom) []chatRoom {
	out := make([]chatRoom, len(rooms))
	for i, r := range rooms {
		out[i] = chatRoom{r.Room, r.Members}
	}
	return out
}
