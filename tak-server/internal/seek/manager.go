// Package seek manages open seeks: offers to play that another player can
// accept to start a game.
package seek

import (
	"cmp"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
)

// ErrIncompatible means the posting session's protocol version can't
// display a game with the requested settings.
var ErrIncompatible = errors.New("seek settings not supported by client protocol version")

var (
	ErrNotFound = errors.New("no such seek")
	ErrNotYours = errors.New("not your seek")
)

const defaultSize = 5

// Listener is a session that owns seeks and receives seek updates.
type Listener interface {
	Send(event protocol.Event)
	Level() int
	JSON() bool // the game manager lets JSON owners play several games
}

// viewer is a Listener that is shown only some seeks besides its level:
// a JSON session doesn't see seeks addressed to other players.
type viewer interface {
	Sees(seek protocol.Seek) bool
}

// Request describes a seek to post.
type Request struct {
	Creator  string
	Bot      bool
	Rating   int  // the creator's; 0 for none
	Unrated  bool // the creator's games aren't rated
	Opponent string
	// OneGamePerOpponent refuses an acceptor already playing the creator.
	OneGamePerOpponent bool
	Settings           protocol.GameSettings
	// PNTID links the seek to a tournament game, 0 if none.
	PNTID int
}

// Seek is an open seek and the session that posted it.
type Seek struct {
	protocol.Seek
	Owner Listener
	PNTID int
}

// Manager holds every open seek. A text session has at most one, which a
// new post replaces. A JSON player can have several (Create).
type Manager struct {
	// announce keeps updates in the order of the changes they report, so
	// listeners always see a seek's "new" before its "remove", while mu is
	// free during the broadcast. Taken before mu.
	announce  sync.Mutex
	mu        sync.Mutex
	lastID    int
	seeks     map[int]*Seek
	byOwner   map[Listener]*Seek
	listeners map[Listener]struct{}
	pending   []update // made by the change in progress
}

type update struct {
	event protocol.Event
	seek  protocol.Seek
}

func NewManager() *Manager {
	return &Manager{
		seeks:     make(map[int]*Seek),
		byOwner:   make(map[Listener]*Seek),
		listeners: make(map[Listener]struct{}),
	}
}

// Subscribe starts sending seek updates to l, beginning with every current
// seek it can display.
func (m *Manager) Subscribe(l Listener) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listeners[l] = struct{}{}
	m.sendListLocked(l)
}

// Unsubscribe stops sending seek updates to l.
func (m *Manager) Unsubscribe(l Listener) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.listeners, l)
}

// SendList sends l every current seek it can display.
func (m *Manager) SendList(l Listener) {
	// After any broadcast in progress, so the list never shows a change
	// whose update is still to come.
	m.announce.Lock()
	defer m.announce.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sendListLocked(l)
}

// Post replaces owner's seek with a new one.
func (m *Manager) Post(owner Listener, r Request) (Seek, error) {
	// Checked before touching the existing seek, so a rejected post has no
	// side effects.
	if owner.Level() < r.Settings.RequiredLevel() {
		return Seek{}, ErrIncompatible
	}
	var s Seek
	m.change(func() { s = m.addLocked(owner, r, 0, true) })
	return s, nil
}

// Create adds a seek without replacing any of owner's. It stays until it is
// accepted or cancelled, or RemoveCreator removes it.
func (m *Manager) Create(owner Listener, r Request) (Seek, error) {
	if owner.Level() < r.Settings.RequiredLevel() {
		return Seek{}, ErrIncompatible
	}
	var s Seek
	m.change(func() { s = m.addLocked(owner, r, 0, false) })
	return s, nil
}

// CancelID removes seek id, which the player named creator must have made.
func (m *Manager) CancelID(creator string, id int) error {
	m.mu.Lock()
	s, ok := m.seeks[id]
	switch {
	case !ok:
		m.mu.Unlock()
		return ErrNotFound
	case !strings.EqualFold(s.Creator, creator):
		m.mu.Unlock()
		return ErrNotYours
	}
	m.removeLocked(s)
	m.mu.Unlock()
	m.change(func() {}) // sends the queued update, unless a change in progress already has
	return nil
}

// RemoveCreator removes every seek the named player made, once their last
// connection has closed.
func (m *Manager) RemoveCreator(creator string) {
	m.change(func() {
		for _, s := range m.sortedLocked() {
			if strings.EqualFold(s.Creator, creator) {
				m.removeLocked(m.seeks[s.ID])
			}
		}
	})
}

// Cancel removes owner's seek, if it has one.
// Like Remove, it takes the seek at once: an accept sent after the cancel
// must not get the seek while the cancel waits for a broadcast.
func (m *Manager) Cancel(owner Listener) {
	m.mu.Lock()
	m.removeOwnerLocked(owner)
	m.mu.Unlock()
	m.change(func() {}) // sends the queued update, unless a change in progress already has
}

// Remove takes seek id off the list, reporting whether it was there.
// The seek is taken at once, without waiting for broadcasts in progress, so
// a caller holding players for it (Accept) learns quickly if it's gone. Its
// update is queued in order behind them and sent before Remove returns; a
// session that gets a list in between sees a remove for a seek it never
// had, which clients ignore.
func (m *Manager) Remove(id int) bool {
	m.mu.Lock()
	s, ok := m.seeks[id]
	if ok {
		m.removeLocked(s)
	}
	m.mu.Unlock()
	if ok {
		m.change(func() {}) // sends the queued update, unless a change in progress already has
	}
	return ok
}

// RematchResult is the outcome of Rematch: either the opponent had already
// offered a rematch (AcceptID is their seek), or a new rematch seek was
// posted (Created).
type RematchResult struct {
	AcceptID int
	Created  Seek
}

// Rematch offers a rematch of gameID, replacing owner's seek. If a rematch
// seek for that game is already addressed to the requester by the opponent
// they named, it is left for them to accept instead of posting a second one.
// Matching the creator too stops a third player from posting a rematch of
// someone else's game and having it auto-accepted in place of the real one.
// With replace false, as for JSON, owner's other seeks stay.
func (m *Manager) Rematch(owner Listener, gameID int, request Request, replace bool) (RematchResult, error) {
	if owner.Level() < request.Settings.RequiredLevel() {
		return RematchResult{}, ErrIncompatible
	}
	var result RematchResult
	m.change(func() {
		if replace {
			m.removeOwnerLocked(owner)
		}
		for _, s := range m.seeks {
			if s.RematchOf == gameID && strings.EqualFold(s.Opponent, request.Creator) &&
				strings.EqualFold(s.Creator, request.Opponent) {
				result.AcceptID = s.ID
				return
			}
		}
		result.Created = m.addLocked(owner, request, gameID, replace)
	})
	return result, nil
}

// RefreshRatings sets each open seek's rating to rating(creator), sending
// a seek.updated for each that changed. rating is called without the lock
// held; a seek that goes meanwhile is skipped.
func (m *Manager) RefreshRatings(rating func(creator string) (int, bool)) {
	now := map[int]int{}
	for _, s := range m.List() {
		if r, ok := rating(s.Creator); ok && r != s.Rating {
			now[s.ID] = r
		}
	}
	m.change(func() {
		for id, r := range now {
			if s, ok := m.seeks[id]; ok {
				s.Rating = r
				m.pending = append(m.pending, update{protocol.SeekUpdated{Seek: s.Seek}, s.Seek})
			}
		}
	})
}

// change runs f under the lock, then sends the updates it made after
// releasing it.
func (m *Manager) change(f func()) {
	m.announce.Lock()
	defer m.announce.Unlock()
	m.mu.Lock()
	f()
	updates := m.pending
	m.pending = nil
	if len(updates) == 0 {
		m.mu.Unlock()
		return
	}
	// A session subscribing after this snapshot gets the list with these
	// changes in it, so it must not get the updates too.
	listeners := slices.Collect(maps.Keys(m.listeners))
	m.mu.Unlock()
	for _, u := range updates {
		broadcast(listeners, u)
	}
}

// Get returns the seek with the given ID.
func (m *Manager) Get(id int) (Seek, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.seeks[id]
	if !ok {
		return Seek{}, false
	}
	return *s, true
}

// List returns every open seek, ordered by ID.
func (m *Manager) List() []Seek {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sortedLocked()
}

// addLocked adds a seek; with replace, as owner's one seek, replacing any.
func (m *Manager) addLocked(owner Listener, request Request, rematchOf int, replace bool) Seek {
	if replace {
		m.removeOwnerLocked(owner)
	}
	m.lastID++
	newSeek := &Seek{
		ID:      m.lastID,
		Creator: request.Creator,
		Bot:     request.Bot,
		Rating:  request.Rating,

		CreatorUnrated: request.Unrated,
		Opponent:       request.Opponent,
		GameSettings:   normalize(request.Settings),
		Owner:          owner,
		PNTID:          request.PNTID,
		RematchOf:      rematchOf,

		OneGamePerOpponent: request.OneGamePerOpponent,
	}
	m.seeks[newSeek.ID] = newSeek
	if replace {
		m.byOwner[owner] = newSeek
	}
	m.pending = append(m.pending, update{protocol.SeekAdded{Seek: newSeek.Seek}, newSeek.Seek})
	return *newSeek
}

func (m *Manager) removeOwnerLocked(owner Listener) {
	if s, ok := m.byOwner[owner]; ok {
		m.removeLocked(s)
	}
}

func (m *Manager) removeLocked(s *Seek) {
	if m.byOwner[s.Owner] == s {
		delete(m.byOwner, s.Owner)
	}
	delete(m.seeks, s.ID)
	m.pending = append(m.pending, update{protocol.SeekRemoved{Seek: s.Seek}, s.Seek})
}

// broadcast sends u to every listener that can display its seek. Protocol
// versions, seek settings and who a listener is never change, so a listener
// that was skipped for a seek's "new" is skipped for its "remove" too.
func broadcast(listeners []Listener, u update) {
	for _, l := range listeners {
		if shown(l, u.seek) {
			l.Send(u.event)
		}
	}
}

func shown(l Listener, s protocol.Seek) bool {
	if v, ok := l.(viewer); ok && !v.Sees(s) {
		return false
	}
	return l.Level() >= s.RequiredLevel()
}

func (m *Manager) sendListLocked(l Listener) {
	var list protocol.SeekList
	for _, s := range m.sortedLocked() {
		if shown(l, s.Seek) {
			list.Seeks = append(list.Seeks, s.Seek)
		}
	}
	l.Send(list)
}

func (m *Manager) sortedLocked() []Seek {
	out := make([]Seek, 0, len(m.seeks))
	for _, s := range m.seeks {
		out = append(out, *s)
	}
	slices.SortFunc(out, func(a, b Seek) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

// normalize clamps settings to what the server supports. The text protocol
// only sends non-negative numbers; the REST API could send negative ones.
func normalize(g protocol.GameSettings) protocol.GameSettings {
	if g.Size < 3 || g.Size > 8 {
		g.Size = defaultSize
	}
	g.Komi = max(min(g.Komi, 8), 0)
	g.Pieces = max(min(g.Pieces, 80), 10)
	g.Capstones = max(min(g.Capstones, 5), 0)
	g.Time = max(g.Time, 0)
	g.Increment = max(g.Increment, 0)
	g.ExtraTimeTrigger = max(g.ExtraTimeTrigger, 0)
	g.ExtraTimeAmount = max(g.ExtraTimeAmount, 0)
	return g
}
