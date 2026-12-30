package chat

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
)

type member struct {
	mu     sync.Mutex
	events []protocol.Event
}

func (m *member) Send(ev protocol.Event) { m.mu.Lock(); m.events = append(m.events, ev); m.mu.Unlock() }

func (m *member) take() []protocol.Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	ev := m.events
	m.events = nil
	return ev
}

func newService() (*Service, *bytes.Buffer) {
	var log bytes.Buffer
	return NewService(slog.New(slog.NewTextHandler(&log, nil))), &log
}

func (s *Service) roomCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.rooms)
}

func TestShout(t *testing.T) {
	s, log := newService()
	a, b := &member{}, &member{}
	s.Shout(Sender{Name: "alice", Session: a}, []Member{a, b}, "hello")
	want := []protocol.Event{protocol.Shout{From: "alice", Text: "hello"}}
	for _, m := range []*member{a, b} {
		if got := m.take(); !slices.Equal(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	}
	// Logged unmasked, for moderators.
	if !strings.Contains(log.String(), `msg=shout player=alice gagged=false text=hello`) {
		t.Errorf("log: %s", log.String())
	}
}

func TestGaggedShoutOnlyEchoes(t *testing.T) {
	s, log := newService()
	a, b := &member{}, &member{}
	s.Shout(Sender{Name: "alice", Gagged: true, Session: a}, []Member{a, b}, "hello")
	if got := a.take(); !slices.Equal(got, []protocol.Event{protocol.Shout{From: "alice", Text: mutedNotice}}) {
		t.Errorf("sender got %v", got)
	}
	if got := b.take(); len(got) != 0 {
		t.Errorf("others got %v", got)
	}
	if !strings.Contains(log.String(), "gagged=true") {
		t.Errorf("gagged shouts are still logged: %s", log.String())
	}
}

func TestRooms(t *testing.T) {
	s, _ := newService()
	a, b, c := &member{}, &member{}, &member{}
	s.Join("lobby", a, "a")
	s.Join("lobby", b, "b")
	s.Join("lobby", a, "a") // joining twice is harmless
	// Text's confirmation each time; JSON's who-joined only on a new join,
	// to everyone in the room.
	if got := a.take(); !slices.Equal(got, []protocol.Event{
		protocol.RoomJoined{Room: "lobby"}, protocol.RoomMemberJoined{Room: "lobby", Name: "a"},
		protocol.RoomMemberJoined{Room: "lobby", Name: "b"}, protocol.RoomJoined{Room: "lobby"},
	}) {
		t.Errorf("joins: %v", got)
	}
	if got := b.take(); !slices.Equal(got, []protocol.Event{protocol.RoomJoined{Room: "lobby"}, protocol.RoomMemberJoined{Room: "lobby", Name: "b"}}) {
		t.Errorf("b's joins: %v", got)
	}

	if err := s.ShoutRoom(Sender{Name: "alice", Session: a}, "lobby", "hi"); err != nil {
		t.Fatal(err)
	}
	want := []protocol.Event{protocol.RoomShout{Room: "lobby", From: "alice", Text: "hi"}}
	for _, m := range []*member{a, b} {
		if got := m.take(); !slices.Equal(got, want) {
			t.Errorf("member got %v", got)
		}
	}

	// Non-members can't shout into a room, and don't hear it.
	if err := s.ShoutRoom(Sender{Name: "carol", Session: c}, "lobby", "hi"); !errors.Is(err, ErrNotInRoom) {
		t.Errorf("non-member: %v", err)
	}
	if err := s.ShoutRoom(Sender{Name: "carol", Session: c}, "nowhere", "hi"); !errors.Is(err, ErrNotInRoom) {
		t.Errorf("missing room: %v", err)
	}
	if len(a.take())+len(b.take())+len(c.take()) != 0 {
		t.Error("refused shouts must not be delivered")
	}

	if !s.Leave("lobby", b) {
		t.Error("Leave of a member should report it was in the room")
	}
	s.ShoutRoom(Sender{Name: "alice", Session: a}, "lobby", "bye")
	left := protocol.RoomMemberLeft{Room: "lobby", Name: "b"}
	if got := b.take(); !slices.Equal(got, []protocol.Event{left}) {
		t.Errorf("left member got %v", got)
	}
	if got := a.take(); len(got) != 2 || got[0] != left {
		t.Errorf("remaining member got %v", got)
	}
	if err := s.ShoutRoom(Sender{Name: "bob", Session: b}, "lobby", "hi"); !errors.Is(err, ErrNotInRoom) {
		t.Errorf("after leaving: %v", err)
	}

	// The room goes away with its last member; leaving again is harmless.
	s.Leave("lobby", a)
	if s.Leave("lobby", a) || s.Leave("never-joined", a) {
		t.Error("Leave of a non-member should report it wasn't in the room")
	}
	if n := s.roomCount(); n != 0 {
		t.Errorf("%d rooms left", n)
	}
}

func TestGaggedRoomShout(t *testing.T) {
	s, _ := newService()
	a, b := &member{}, &member{}
	s.Join("lobby", a, "a")
	s.Join("lobby", b, "b")
	a.take()
	b.take()
	if err := s.ShoutRoom(Sender{Name: "alice", Gagged: true, Session: a}, "lobby", "hi"); err != nil {
		t.Fatal(err)
	}
	if got := a.take(); !slices.Equal(got, []protocol.Event{protocol.RoomShout{Room: "lobby", From: "alice", Text: mutedNotice}}) {
		t.Errorf("sender got %v", got)
	}
	if got := b.take(); len(got) != 0 {
		t.Errorf("member got %v", got)
	}
}

func TestLeaveAll(t *testing.T) {
	s, _ := newService()
	a, b := &member{}, &member{}
	s.Join("one", a, "a")
	s.Join("two", a, "a")
	s.Join("two", b, "b")
	if got := s.JoinedRooms(a); !slices.Equal(got, []string{"one", "two"}) {
		t.Errorf("a's rooms %v", got)
	}
	s.LeaveAll(a)
	if got := s.JoinedRooms(a); len(got) != 0 {
		t.Errorf("a's rooms after LeaveAll %v", got)
	}
	if n := s.roomCount(); n != 1 {
		t.Errorf("%d rooms, want only b's", n)
	}
	if got := b.take(); !slices.Contains(got, protocol.Event(protocol.RoomMemberLeft{Room: "two", Name: "a"})) {
		t.Errorf("b wasn't told a left: %v", got)
	}
	a.take()
	s.ShoutRoom(Sender{Name: "bob", Session: b}, "two", "hi")
	if got := a.take(); len(got) != 0 {
		t.Errorf("a got %v after leaving", got)
	}
}

func TestTell(t *testing.T) {
	s, log := newService()
	sender, target := &member{}, &member{}
	if err := s.Tell(Sender{Name: "alice", Session: sender}, "Bobby", target, "secret"); err != nil {
		t.Fatal(err)
	}
	if got := target.take(); !slices.Equal(got, []protocol.Event{protocol.TellReceived{From: "alice", Text: "secret"}}) {
		t.Errorf("target got %v", got)
	}
	if got := sender.take(); !slices.Equal(got, []protocol.Event{protocol.Told{To: "Bobby", Text: "secret"}}) {
		t.Errorf("sender got %v", got)
	}
	if strings.Contains(strings.ToLower(log.String()), "secret") {
		t.Errorf("tell text must not be logged: %s", log.String())
	}
	if !strings.Contains(log.String(), "msg=tell player=alice to=Bobby") {
		t.Errorf("log: %s", log.String())
	}
}

func TestTellOffline(t *testing.T) {
	s, _ := newService()
	sender := &member{}
	if err := s.Tell(Sender{Name: "alice", Session: sender}, "bobby", nil, "hi"); !errors.Is(err, ErrNotOnline) {
		t.Errorf("err %v", err)
	}
	if got := sender.take(); len(got) != 0 {
		t.Errorf("sender got %v", got)
	}
}

func TestGaggedTell(t *testing.T) {
	s, _ := newService()
	sender, target := &member{}, &member{}
	s.Tell(Sender{Name: "alice", Gagged: true, Session: sender}, "bobby", target, "hi")
	if got := sender.take(); !slices.Equal(got, []protocol.Event{protocol.Told{To: "bobby", Text: mutedNotice}}) {
		t.Errorf("sender got %v", got)
	}
	if got := target.take(); len(got) != 0 {
		t.Errorf("target got %v", got)
	}
}

func TestMessagesAreCut(t *testing.T) {
	s, _ := newService()
	a := &member{}
	long := strings.Repeat("😀", 300)
	s.Shout(Sender{Name: "alice", Session: a}, []Member{a}, long)
	got := a.take()[0].(protocol.Shout).Text
	if n := len([]rune(got)); n != MaxMessage {
		t.Errorf("%d characters, want %d", n, MaxMessage)
	}
	for in, want := range map[string]string{
		"":                             "",
		"short":                        "short",
		strings.Repeat("a", 256):       strings.Repeat("a", 256),
		strings.Repeat("a", 257):       strings.Repeat("a", 256),
		strings.Repeat("é", 257) + "x": strings.Repeat("é", 256),
	} {
		if got := truncate(in); got != want {
			t.Errorf("truncate(%d runes) = %d runes", len([]rune(in)), len([]rune(got)))
		}
	}
}

func TestConcurrentRooms(t *testing.T) {
	s, _ := newService()
	var wg sync.WaitGroup
	for range 20 {
		m := &member{}
		wg.Go(func() {
			for range 50 {
				s.Join("busy", m, "m")
				s.ShoutRoom(Sender{Name: "x", Session: m}, "busy", "hi")
				s.LeaveAll(m)
			}
		})
	}
	wg.Wait()
	if n := s.roomCount(); n != 0 {
		t.Errorf("%d rooms left", n)
	}
}

// Shouts, room shouts and tells share one limit per player, so switching
// between them doesn't get around it, and one player's flood doesn't limit
// anyone else.
func TestMessagesRateLimitedPerPlayer(t *testing.T) {
	s, _ := newService()
	a, b := &member{}, &member{}
	alice := Sender{Name: "alice", Session: a}
	s.Join("room", a, "a")
	a.take()

	for i := range messagesPerPlayer {
		var err error
		switch i % 3 {
		case 0:
			err = s.Shout(alice, []Member{a, b}, "hi")
		case 1:
			err = s.ShoutRoom(alice, "room", "hi")
		case 2:
			err = s.Tell(alice, "bob", b, "hi")
		}
		if err != nil {
			t.Fatalf("message %d: %v", i, err)
		}
	}
	b.take()
	var tooFast *TooFastError
	if err := s.Shout(alice, []Member{a, b}, "spam"); !errors.Is(err, ErrTooFast) || !errors.As(err, &tooFast) || tooFast.RetryAfter <= 0 {
		t.Errorf("shout over the limit: got %v, want ErrTooFast with a wait", err)
	}
	if err := s.ShoutRoom(alice, "room", "spam"); !errors.Is(err, ErrTooFast) {
		t.Errorf("room shout over the limit: got %v, want ErrTooFast", err)
	}
	if err := s.Tell(alice, "bob", b, "spam"); !errors.Is(err, ErrTooFast) {
		t.Errorf("tell over the limit: got %v, want ErrTooFast", err)
	}
	if got := b.take(); len(got) != 0 {
		t.Errorf("limited messages were delivered: %v", got)
	}
	if err := s.Shout(Sender{Name: "bob", Session: b}, []Member{a, b}, "hi"); err != nil {
		t.Errorf("bob is limited by alice's flood: %v", err)
	}
}

func TestRoomsPerMemberCapped(t *testing.T) {
	s, _ := newService()
	a, b := &member{}, &member{}
	for i := range maxRoomsPerMember {
		if err := s.Join(fmt.Sprint("room", i), a, "a"); err != nil {
			t.Fatalf("room %d: %v", i, err)
		}
	}
	if err := s.Join("one-too-many", a, "a"); !errors.Is(err, ErrTooManyRooms) {
		t.Errorf("over the cap: %v, want ErrTooManyRooms", err)
	}
	if s.roomCount() != maxRoomsPerMember {
		t.Errorf("a refused join created a room: %d rooms", s.roomCount())
	}
	if err := s.Join("room0", a, "a"); err != nil {
		t.Errorf("rejoining a room already in doesn't count: %v", err)
	}
	if err := s.Join("one-too-many", b, "b"); err != nil {
		t.Errorf("another member has their own cap: %v", err)
	}
	s.Leave("room0", a)
	s.Leave("room0", a) // leaving twice frees only one slot
	if err := s.Join("one-too-many", a, "a"); err != nil {
		t.Errorf("after leaving a room: %v", err)
	}
	if err := s.Join("another", a, "a"); !errors.Is(err, ErrTooManyRooms) {
		t.Errorf("leaving twice freed two slots: %v", err)
	}

	s.LeaveAll(a)
	s.LeaveAll(b)
	s.mu.Lock()
	left := len(s.joined)
	s.mu.Unlock()
	if left != 0 || s.roomCount() != 0 {
		t.Errorf("after everyone left: %d members counted, %d rooms", left, s.roomCount())
	}
}
