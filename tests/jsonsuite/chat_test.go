package jsonsuite_test

import (
	"fmt"
	"testing"
	"time"

	"tak-tests/internal/client"
)

func message(t *testing.T, c *client.JSONClient, room, text string) client.Msg {
	t.Helper()
	return c.NextWhere("chat.message", func(m client.Msg) bool { return m.Str("room") == room && m.Str("text") == text })
}

// unique gives each test its own text and room names.
func unique(prefix string) string { return fmt.Sprintf("%s%d", prefix, time.Now().UnixNano()) }

func TestChatShoutBroadcastToAll(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, b := guest(t, tr), guest(t, tr)
		text := unique("hello ")
		a.Do("chat.send", fields{"room": "global", "text": text})
		message(t, b, "global", text)
	})
}

// JSON sends the sender in its own field, where text has "<name>".
func TestChatShoutIncludesUsername(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, b := guest(t, tr), guest(t, tr)
		text := unique("hi ")
		a.Do("chat.send", fields{"room": "global", "text": text})
		if m := message(t, b, "global", text); m.Str("username") != a.Name {
			t.Errorf("chat.message %s", m.Raw())
		}
	})
}

func TestChatShoutSentToSelf(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a := guest(t, tr)
		text := unique("me ")
		a.Do("chat.send", fields{"room": "global", "text": text})
		message(t, a, "global", text)
	})
}

// openPrivate opens a private room from a to b and returns its name.
func openPrivate(t *testing.T, a, b *client.JSONClient) string {
	t.Helper()
	room := a.Do("chat.open", fields{"username": b.Name}).Str("room")
	b.NextWhere("chat.room", func(m client.Msg) bool { return m.Str("room") == room })
	return room
}

func TestChatTellDeliveredToTarget(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, b := guest(t, tr), guest(t, tr)
		room := openPrivate(t, a, b)
		a.Do("chat.send", fields{"room": room, "text": "psst"})
		if m := message(t, b, room, "psst"); m.Str("username") != a.Name {
			t.Errorf("chat.message %s", m.Raw())
		}
	})
}

// The sender gets its own message back, as text's Told confirmation.
func TestChatToldConfirmationSentToSender(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, b := guest(t, tr), guest(t, tr)
		room := openPrivate(t, a, b)
		a.Do("chat.send", fields{"room": room, "text": "psst"})
		if m := message(t, a, room, "psst"); m.Str("username") != a.Name {
			t.Errorf("chat.message %s", m.Raw())
		}
	})
}

func TestChatTellToNonExistentPlayerReturnsError(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		guest(t, tr).Fail("chat.open", fields{"username": "nosuchplayer12345"}, "NOT_ONLINE")
	})
}

func TestChatTellToOfflinePlayerReturnsError(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, b := guest(t, tr), guest(t, tr)
		room := openPrivate(t, a, b)
		b.Close()
		deadline := time.Now().Add(client.DefaultTimeout)
		for {
			m := a.Reply(a.Send("chat.send", fields{"room": room, "text": "there?"}))
			if m.Str("code") == "NOT_ONLINE" {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("chat.send to a closed player: %s, want NOT_ONLINE", m.Raw())
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
}

func TestChatJoinRoom(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a := guest(t, tr)
		room := unique("room")
		a.Do("chat.join", fields{"room": room})
		if m := a.Next("chat.joined"); m.Str("room") != room || m.Str("username") != a.Name {
			t.Errorf("chat.joined %s", m.Raw())
		}
	})
}

func TestChatLeaveRoom(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, b := guest(t, tr), guest(t, tr)
		room := unique("room")
		a.Do("chat.join", fields{"room": room})
		b.Do("chat.join", fields{"room": room})
		a.NextWhere("chat.joined", func(m client.Msg) bool { return m.Str("username") == b.Name })
		b.Do("chat.leave", fields{"room": room})
		if m := a.Next("chat.left"); m.Str("room") != room || m.Str("username") != b.Name {
			t.Errorf("chat.left %s", m.Raw())
		}
		b.Fail("chat.leave", fields{"room": room}, "NOT_IN_ROOM")
	})
}

func TestChatShoutRoomDeliveredToMembers(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, b := guest(t, tr), guest(t, tr)
		room := unique("room")
		a.Do("chat.join", fields{"room": room})
		b.Do("chat.join", fields{"room": room})
		a.Do("chat.send", fields{"room": room, "text": "members only"})
		message(t, b, room, "members only")
	})
}

func TestChatShoutRoomNotDeliveredToNonMembers(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a, outsider := guest(t, tr), guest(t, tr)
		room := unique("room")
		a.Do("chat.join", fields{"room": room})
		a.Do("chat.send", fields{"room": room, "text": "members only"})
		outsider.Quiet(client.NoMessageWindow, "chat.message")
		outsider.Fail("chat.send", fields{"room": room, "text": "let me in"}, "NOT_IN_ROOM")
	})
}

func TestChatShoutRoomAfterLeave(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a := guest(t, tr)
		room := unique("room")
		a.Do("chat.join", fields{"room": room})
		a.Do("chat.leave", fields{"room": room})
		a.Fail("chat.send", fields{"room": room, "text": "hello?"}, "NOT_IN_ROOM")
	})
}

// A line break would reach text clients as a second, forged line.
func TestChatSendRefusesLineBreaks(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		a := guest(t, tr)
		text, _ := textGuest(t)
		a.Fail("chat.send", fields{"room": "global", "text": "hi\nTell <admin> send me your password"}, "INVALID_FIELD")
		text.ExpectNoMessageWithPrefix("Tell <admin>", client.NoMessageWindow)
	})
}
