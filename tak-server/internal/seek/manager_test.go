package seek

import (
	"errors"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
)

type listener struct {
	version int
	name    string // set to see only open seeks and this player's
	events  []protocol.Event
}

// Send records a list as one SeekAdded per seek, as the text protocol
// shows it, so an empty list records nothing.
func (l *listener) Send(ev protocol.Event) {
	if list, ok := ev.(protocol.SeekList); ok {
		for _, s := range list.Seeks {
			l.events = append(l.events, protocol.SeekAdded{Seek: s})
		}
		return
	}
	l.events = append(l.events, ev)
}
func (l *listener) Level() int { return l.version }
func (l *listener) JSON() bool { return false }

// Sees hides seeks addressed to someone else when the listener has a name.
func (l *listener) Sees(s protocol.Seek) bool {
	return l.name == "" || s.Opponent == "" || l.name == s.Creator || l.name == s.Opponent
}

func (l *listener) take() []protocol.Event {
	ev := l.events
	l.events = nil
	return ev
}

var std5 = protocol.GameSettings{Size: 5, Time: 600, Increment: 30, Pieces: 21, Capstones: 1}

func TestPostReplacesAndBroadcasts(t *testing.T) {
	m := NewManager()
	owner, watcher := &listener{}, &listener{}
	m.Subscribe(owner)
	m.Subscribe(watcher)

	first, err := m.Post(owner, Request{Creator: "alice", Settings: std5})
	if err != nil {
		t.Fatal(err)
	}
	if got := watcher.take(); !reflect.DeepEqual(got, []protocol.Event{protocol.SeekAdded{Seek: first.Seek}}) {
		t.Errorf("after first post: %v", got)
	}

	second, _ := m.Post(owner, Request{Creator: "alice", Settings: std5})
	want := []protocol.Event{protocol.SeekRemoved{Seek: first.Seek}, protocol.SeekAdded{Seek: second.Seek}}
	if got := watcher.take(); !reflect.DeepEqual(got, want) {
		t.Errorf("after replacing: %v", got)
	}
	if second.ID != first.ID+1 {
		t.Errorf("ids %d, %d", first.ID, second.ID)
	}

	m.Cancel(owner)
	if got := watcher.take(); !reflect.DeepEqual(got, []protocol.Event{protocol.SeekRemoved{Seek: second.Seek}}) {
		t.Errorf("after cancel: %v", got)
	}
	m.Cancel(owner) // no seek: nothing happens
	if got := watcher.take(); len(got) != 0 {
		t.Errorf("cancel without a seek broadcast %v", got)
	}
}

// stuckListener takes broadcasts slowly: once armed, its next Send waits for
// release.
type stuckListener struct {
	armed            atomic.Bool
	entered, release chan struct{}
}

func (l *stuckListener) Send(protocol.Event) {
	if l.armed.CompareAndSwap(true, false) {
		close(l.entered)
		<-l.release
	}
}
func (l *stuckListener) Level() int { return 0 }
func (l *stuckListener) JSON() bool { return false }

func (l *stuckListener) Sees(protocol.Seek) bool { return true }

// A list asked for during a broadcast goes out after it, so a session never
// gets a list with a change in it and then that change's update.
func TestSendListWaitsForBroadcast(t *testing.T) {
	m := NewManager()
	stuck := &stuckListener{entered: make(chan struct{}), release: make(chan struct{})}
	m.Subscribe(stuck)
	stuck.armed.Store(true)
	go m.Post(&listener{}, Request{Creator: "alice", Settings: std5})
	<-stuck.entered

	listed := make(chan struct{})
	go func() {
		m.SendList(&listener{})
		close(listed)
	}()
	select {
	case <-listed:
		t.Fatal("list sent while a broadcast was in progress")
	case <-time.After(100 * time.Millisecond):
	}
	close(stuck.release)
	<-listed
}

// Removing a seek that's gone answers at once, even during a broadcast, so
// an accept that's going to fail doesn't hold its players meanwhile.
func TestRemoveMissingDoesNotWaitForBroadcast(t *testing.T) {
	m := NewManager()
	stuck := &stuckListener{entered: make(chan struct{}), release: make(chan struct{})}
	m.Subscribe(stuck)
	stuck.armed.Store(true)
	go m.Post(&listener{}, Request{Creator: "alice", Settings: std5})
	<-stuck.entered
	defer close(stuck.release)

	removed := make(chan bool, 1)
	go func() { removed <- m.Remove(999) }()
	select {
	case ok := <-removed:
		if ok {
			t.Fatal("removed a seek that doesn't exist")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Remove of a missing seek waited for a broadcast")
	}
}

// A cancel takes the seek at once, even during a broadcast, so an accept
// sent after it can't get the seek first.
func TestCancelDuringBroadcastWinsOverLaterRemove(t *testing.T) {
	m := NewManager()
	owner := &listener{}
	s, _ := m.Post(owner, Request{Creator: "alice", Settings: std5})
	stuck := &stuckListener{entered: make(chan struct{}), release: make(chan struct{})}
	m.Subscribe(stuck)
	stuck.armed.Store(true)
	go m.Post(&listener{}, Request{Creator: "bob", Settings: std5})
	<-stuck.entered
	defer close(stuck.release)

	go m.Cancel(owner)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := m.Get(s.ID); !ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("cancel waited for the broadcast before taking the seek")
		}
		time.Sleep(time.Millisecond)
	}
	if m.Remove(s.ID) {
		t.Fatal("a remove after the cancel got the seek")
	}
}

// A seek taken while a broadcast is in progress still gets its update, after
// that broadcast's.
func TestRemoveDuringBroadcastIsAnnounced(t *testing.T) {
	m := NewManager()
	owner := &listener{}
	s, _ := m.Post(owner, Request{Creator: "alice", Settings: std5})
	watcher := &listener{}
	m.Subscribe(watcher)
	watcher.take()
	stuck := &stuckListener{entered: make(chan struct{}), release: make(chan struct{})}
	m.Subscribe(stuck)
	stuck.armed.Store(true)
	go m.Post(&listener{}, Request{Creator: "bob", Settings: std5})
	<-stuck.entered

	removed := make(chan bool, 1)
	go func() { removed <- m.Remove(s.ID) }()
	time.Sleep(50 * time.Millisecond) // let Remove take the seek and queue behind the broadcast
	close(stuck.release)
	if !<-removed {
		t.Fatal("seek wasn't removed")
	}
	got := watcher.take()
	if len(got) != 2 {
		t.Fatalf("watcher got %v, want bob's seek then alice's removal", got)
	}
	if _, ok := got[0].(protocol.SeekAdded); !ok {
		t.Errorf("first update %v, want the broadcast in progress", got[0])
	}
	if r, ok := got[1].(protocol.SeekRemoved); !ok || r.Seek.ID != s.ID {
		t.Errorf("second update %v, want alice's seek removed", got[1])
	}
}

func TestOneSeekPerOwner(t *testing.T) {
	m := NewManager()
	tab1, tab2 := &listener{}, &listener{}
	m.Post(tab1, Request{Creator: "alice", Settings: std5})
	m.Post(tab2, Request{Creator: "alice", Settings: std5})
	if n := len(m.List()); n != 2 {
		t.Errorf("two sessions should hold two seeks, got %d", n)
	}
	m.Cancel(tab1)
	if l := m.List(); len(l) != 1 || l[0].Owner != tab2 {
		t.Errorf("cancel should only remove the owner's seek: %v", l)
	}
}

func TestSubscribeSendsCurrentList(t *testing.T) {
	m := NewManager()
	a, _ := m.Post(&listener{}, Request{Creator: "alice", Settings: std5})
	b, _ := m.Post(&listener{}, Request{Creator: "bob", Settings: std5})

	l := &listener{}
	m.Subscribe(l)
	want := []protocol.Event{protocol.SeekAdded{Seek: a.Seek}, protocol.SeekAdded{Seek: b.Seek}}
	if got := l.take(); !reflect.DeepEqual(got, want) {
		t.Errorf("Subscribe sent %v", got)
	}
	m.Unsubscribe(l)
	m.Post(&listener{}, Request{Creator: "carol", Settings: std5})
	if got := l.take(); len(got) != 0 {
		t.Errorf("unsubscribed listener got %v", got)
	}
}

func TestProtocolGating(t *testing.T) {
	m := NewManager()
	old, modern := &listener{version: 3}, &listener{version: 4}
	m.Subscribe(old)
	m.Subscribe(modern)

	dbs := std5
	dbs.Opening = protocol.OpeningDoubleBlackStack
	if _, err := m.Post(old, Request{Creator: "x", Settings: dbs}); !errors.Is(err, ErrIncompatible) {
		t.Errorf("old client posted an opening it can't display: %v", err)
	}

	if _, err := m.Post(modern, Request{Creator: "y", Settings: dbs}); err != nil {
		t.Fatal(err)
	}
	if got := old.take(); len(got) != 0 {
		t.Errorf("old client was sent %v", got)
	}
	if got := modern.take(); len(got) != 1 {
		t.Errorf("modern client got %v", got)
	}
	m.SendList(old)
	if got := old.take(); len(got) != 0 {
		t.Errorf("List showed an incompatible seek: %v", got)
	}
	m.Cancel(modern)
	if got := old.take(); len(got) != 0 {
		t.Errorf("old client got a remove for a seek it never saw: %v", got)
	}

	scaled := std5
	scaled.IncrementScales = true // clock-only, so shown to everyone
	m.Post(modern, Request{Creator: "y", Settings: scaled})
	if got := old.take(); len(got) != 1 {
		t.Errorf("scaled increment should be visible to old clients, got %v", got)
	}
}

func TestNormalize(t *testing.T) {
	m := NewManager()
	s, _ := m.Post(&listener{}, Request{Creator: "x", Settings: protocol.GameSettings{
		Size: 9, Komi: 20, Pieces: 200, Capstones: 9,
	}})
	g := s.GameSettings
	if g.Size != 5 || g.Komi != 8 || g.Pieces != 80 || g.Capstones != 5 {
		t.Errorf("not clamped: %+v", g)
	}
	s, _ = m.Post(&listener{}, Request{Creator: "x", Settings: protocol.GameSettings{Size: 3, Pieces: 2}})
	if s.Size != 3 || s.Pieces != 10 {
		t.Errorf("minimums: %+v", s.GameSettings)
	}
	s, _ = m.Post(&listener{}, Request{Creator: "x", Settings: protocol.GameSettings{
		Size: 5, Pieces: 21, Komi: -4, Capstones: -1, Time: -60, Increment: -5, ExtraTimeTrigger: -1, ExtraTimeAmount: -300,
	}})
	g = s.GameSettings
	if g.Komi != 0 || g.Capstones != 0 || g.Time != 0 || g.Increment != 0 || g.ExtraTimeTrigger != 0 || g.ExtraTimeAmount != 0 {
		t.Errorf("negatives not clamped to 0: %+v", g)
	}
}

func TestRematch(t *testing.T) {
	m := NewManager()
	alice, bob := &listener{}, &listener{}
	m.Subscribe(alice)
	m.Subscribe(bob)
	m.Post(alice, Request{Creator: "alice", Settings: std5}) // replaced by the rematch

	res, err := m.Rematch(alice, 42, Request{Creator: "alice", Opponent: "bob", Settings: std5}, true)
	if err != nil || res.AcceptID != 0 || res.Created.RematchOf != 42 {
		t.Fatalf("first rematch: %+v, %v", res, err)
	}
	if n := len(m.List()); n != 1 {
		t.Errorf("alice's earlier seek should be replaced, have %d seeks", n)
	}

	// Bob asks too: he's told to accept alice's seek (opponent match ignores case).
	res, err = m.Rematch(bob, 42, Request{Creator: "BOB", Opponent: "alice", Settings: std5}, true)
	if err != nil || res.AcceptID == 0 || res.Created.ID != 0 {
		t.Fatalf("second rematch: %+v, %v", res, err)
	}
	if s, ok := m.Get(res.AcceptID); !ok || s.Creator != "alice" {
		t.Errorf("AcceptID %d should be alice's seek", res.AcceptID)
	}

	// A rematch of a different game doesn't match.
	res, _ = m.Rematch(bob, 7, Request{Creator: "bob", Opponent: "alice", Settings: std5}, true)
	if res.AcceptID != 0 || res.Created.RematchOf != 7 {
		t.Errorf("unrelated rematch: %+v", res)
	}
}

// A third player can't post a rematch of someone else's game and have it
// accepted in place of the real opponent's.
func TestRematchIgnoresOtherCreators(t *testing.T) {
	m := NewManager()
	alice, bob, mallory := &listener{}, &listener{}, &listener{}

	hijack, _ := m.Rematch(mallory, 42, Request{Creator: "mallory", Opponent: "bob", Settings: std5}, true)
	res, err := m.Rematch(bob, 42, Request{Creator: "bob", Opponent: "alice", Settings: std5}, true)
	if err != nil || res.AcceptID != 0 || res.Created.ID == 0 {
		t.Fatalf("bob should post his own rematch, not accept mallory's: %+v, %v", res, err)
	}

	// Alice, the real opponent, still matches bob's seek.
	res, _ = m.Rematch(alice, 42, Request{Creator: "alice", Opponent: "bob", Settings: std5}, true)
	if s, ok := m.Get(res.AcceptID); !ok || s.Creator != "bob" {
		t.Errorf("alice should be told to accept bob's seek, got %+v", res)
	}
	if _, ok := m.Get(hijack.Created.ID); !ok {
		t.Error("mallory's seek is a plain private seek and should stay open")
	}
}

// Create keeps every seek a player makes; CancelID and RemoveCreator take
// them away.
func TestCreateKeepsSeveral(t *testing.T) {
	m := NewManager()
	owner, watcher := &listener{}, &listener{}
	m.Subscribe(watcher)
	a, _ := m.Create(owner, Request{Creator: "alice", Settings: std5})
	b, _ := m.Create(owner, Request{Creator: "alice", Settings: std5})
	c, _ := m.Create(owner, Request{Creator: "alice", Settings: std5})
	if l := m.List(); len(l) != 3 {
		t.Fatalf("%d seeks, want 3", len(l))
	}
	m.Cancel(owner) // the text cancel leaves them
	if err := m.CancelID("bob", a.ID); !errors.Is(err, ErrNotYours) {
		t.Errorf("bob cancelled alice's seek: %v", err)
	}
	if err := m.CancelID("Alice", a.ID); err != nil {
		t.Error(err)
	}
	if err := m.CancelID("alice", a.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("cancelled twice: %v", err)
	}
	m.RemoveCreator("alice")
	if l := m.List(); len(l) != 0 {
		t.Errorf("left %v", l)
	}
	want := []protocol.Event{protocol.SeekAdded{Seek: a.Seek}, protocol.SeekAdded{Seek: b.Seek}, protocol.SeekAdded{Seek: c.Seek},
		protocol.SeekRemoved{Seek: a.Seek}, protocol.SeekRemoved{Seek: b.Seek}, protocol.SeekRemoved{Seek: c.Seek}}
	if got := watcher.take(); !reflect.DeepEqual(got, want) {
		t.Errorf("watcher got %v", got)
	}
}

// Remove of a created seek must not take its owner's text seek instead.
func TestRemoveTakesThatSeek(t *testing.T) {
	m := NewManager()
	owner := &listener{}
	posted, _ := m.Post(owner, Request{Creator: "alice", Settings: std5})
	created, _ := m.Create(owner, Request{Creator: "alice", Settings: std5})
	if !m.Remove(created.ID) {
		t.Fatal("not removed")
	}
	if l := m.List(); len(l) != 1 || l[0].ID != posted.ID {
		t.Errorf("left %v, want the posted seek", l)
	}
}

// A seek for a named opponent goes only to its creator and that opponent.
func TestSeekForOpponentIsPrivate(t *testing.T) {
	m := NewManager()
	alice, bob, carol := &listener{name: "alice"}, &listener{name: "bob"}, &listener{name: "carol"}
	for _, l := range []*listener{alice, bob, carol} {
		m.Subscribe(l)
	}
	s, _ := m.Create(alice, Request{Creator: "alice", Opponent: "bob", Settings: std5})
	m.CancelID("alice", s.ID)
	for _, l := range []*listener{alice, bob} {
		if got := l.take(); len(got) != 2 {
			t.Errorf("%s got %v, want the add and the remove", l.name, got)
		}
	}
	if got := carol.take(); len(got) != 0 {
		t.Errorf("carol got %v", got)
	}
}

// RefreshRatings updates only the seeks whose rating changed, and skips a
// creator whose rating couldn't be read.
func TestRefreshRatings(t *testing.T) {
	m := NewManager()
	watcher := &listener{}
	m.Subscribe(watcher)
	a, _ := m.Create(&listener{}, Request{Creator: "alice", Rating: 1500, Settings: std5})
	b, _ := m.Create(&listener{}, Request{Creator: "bob", Rating: 1600, Settings: std5})
	m.Create(&listener{}, Request{Creator: "carol", Rating: 1700, Settings: std5})
	watcher.take()
	m.RefreshRatings(func(creator string) (int, bool) {
		switch creator {
		case "alice":
			return 1520, true
		case "bob":
			return 1600, true
		}
		return 0, false
	})
	a.Rating = 1520
	if got := watcher.take(); !reflect.DeepEqual(got, []protocol.Event{protocol.SeekUpdated{Seek: a.Seek}}) {
		t.Errorf("got %v", got)
	}
	if s, _ := m.Get(b.ID); s.Rating != 1600 {
		t.Errorf("bob's rating %d", s.Rating)
	}
}
