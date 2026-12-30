// Package session connects client connections to the services behind them.
// Manager tracks every open connection; each Session holds one connection's
// state and turns its commands into service calls.
package session

import (
	"context"
	"hash/fnv"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/auth"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/chat"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/games"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/game"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/moderation"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/online"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol/jsonproto"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol/legacy"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol/router"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/seek"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

// kickWait is how long a new login waits for the sessions it replaces to
// finish cleaning up.
const kickWait = time.Second

// presenceInterval is the most often other players are told who is online.
// Every login and logout changes the list, and each broadcast sends the whole
// list to everyone, so broadcasting per change costs O(players²) when many
// log in at once (after a restart, say).
const presenceInterval = time.Second

type Config struct {
	// AllowMultipleSessions lets a player stay logged in on several
	// connections at once. When false, a new login disconnects the old ones.
	AllowMultipleSessions bool
}

type Manager struct {
	ctx        context.Context
	auth       *auth.Service
	players    *online.Registry
	seeks      *seek.Manager
	games      *game.Manager
	chat       *chat.Service
	moderation *moderation.Service
	history    *games.Store // finished games, for rematches
	results    *games.Results
	config     Config
	log        *slog.Logger

	nextID atomic.Int64

	mu       sync.Mutex
	sessions map[*Session]struct{}

	// loginMu serializes logins for the same player, so two simultaneous
	// logins can't both skip kicking the other. One lock per name hash: a
	// login waiting on a slow kick holds up only names sharing its lock.
	loginMu [256]sync.Mutex

	// presenceMu serializes presence broadcasts and the snapshots sent to
	// sessions as they log in, so an older list can't arrive after a newer one.
	presenceMu sync.Mutex
	// presenceVersion counts changes to who is online. A change is made in
	// the registry before it is counted.
	presenceVersion atomic.Int64
	presenceEvery   time.Duration // presenceInterval; 0 broadcasts every change
	// scheduleMu guards when the last broadcast was sent and whether a later
	// one is due.
	scheduleMu   sync.Mutex
	lastPresence time.Time
	presenceDue  bool
}

// Services are what sessions turn client commands into calls on.
type Services struct {
	Auth       *auth.Service
	Players    *online.Registry
	Seeks      *seek.Manager
	Games      *game.Manager
	Chat       *chat.Service
	Moderation *moderation.Service
	History    *games.Store
	Results    *games.Results // results not yet in History
}

// NewManager returns a Manager whose sessions stop their work when ctx ends.
func NewManager(ctx context.Context, services Services, config Config, log *slog.Logger) *Manager {
	return &Manager{
		ctx:           ctx,
		auth:          services.Auth,
		players:       services.Players,
		seeks:         services.Seeks,
		games:         services.Games,
		history:       services.History,
		results:       services.Results,
		chat:          services.Chat,
		moderation:    services.Moderation,
		config:        config,
		log:           log,
		sessions:      make(map[*Session]struct{}),
		presenceEvery: presenceInterval,
	}
}

// Accept starts a session for a new connection and greets the client.
func (m *Manager) Accept(c transport.Conn) transport.Peer {
	id := m.nextID.Add(1)
	log := m.log.With("session", id, "remote", c.RemoteAddr())
	// A WebSocket client chose JSON when connecting. Its first message is
	// session.init's reply, so it gets no text greeting.
	json := c.Framing() == transport.TextFrames
	var codec protocol.Codec = legacy.Codec{}
	if json {
		codec = jsonproto.Codec{}
	}
	conn := router.New(c, codec, log)
	session := &Session{
		id:      id,
		manager: m,
		conn:    conn,
		log:     log,
		done:    make(chan struct{}),
	}
	conn.Bind(session)
	m.mu.Lock()
	m.sessions[session] = struct{}{}
	m.mu.Unlock()

	session.log.Debug("connected")
	if !json {
		session.Send(protocol.Greeting{})
	}
	return conn
}

// RefreshSeekRatings sets each open seek's rating to its poster's current
// one, telling JSON clients about those that changed. Run hourly: ratings
// change only when the rating job runs, and seeks rarely stay open long.
func (m *Manager) RefreshSeekRatings(ctx context.Context) {
	m.seeks.RefreshRatings(func(creator string) (int, bool) {
		p := m.players.Lookup(creator)
		if p == nil {
			return 0, false
		}
		r, err := m.games.Rating(ctx, p)
		if err != nil {
			m.log.Error("refresh seek rating", "player", creator, "err", err)
			return 0, false
		}
		return r, true
	})
}

// CloseAll disconnects every session, e.g. on shutdown, and waits until
// each has sent its farewell and closed, or ctx ends. Without the wait the
// process can exit before clients are told why.
func (m *Manager) CloseAll(ctx context.Context, reason transport.CloseReason) {
	sessions := m.snapshot()
	for _, s := range sessions {
		s.conn.Close(reason)
	}
	for _, s := range sessions {
		select {
		case <-s.done:
		case <-ctx.Done():
			return
		}
	}
}

func (m *Manager) remove(s *Session) {
	m.mu.Lock()
	delete(m.sessions, s)
	m.mu.Unlock()
}

func (m *Manager) snapshot() []*Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*Session, 0, len(m.sessions))
	for s := range m.sessions {
		out = append(out, s)
	}
	return out
}

// bind logs session in as the player acquire returns, replacing that
// player's other sessions if replace is set. acquire runs under the player's
// login lock, so a login that comes second gets the player the first one
// attached, and replaces it. acquire returns nil to refuse the login, and
// bind returns nil.
func (m *Manager) bind(session *Session, name string, replace bool, acquire func() *online.Player) (_ *online.Player, refused string) {
	h := fnv.New32a()
	h.Write([]byte(name))
	mu := &m.loginMu[h.Sum32()%uint32(len(m.loginMu))]
	mu.Lock()
	defer mu.Unlock()
	player := acquire()
	if player == nil {
		return nil, "" // the login was refused
	}

	// JSON connections take precedence: a text login is refused while one
	// is open, or while the player has more games than a text client shows.
	// A JSON login closes the text connections.
	var old []online.Client
	for _, c := range player.Clients() {
		switch json := c.JSON(); {
		case replace && json:
			return nil, "You are logged in on another client. Log out there first"
		case !replace && !json:
			old = append(old, c)
		}
	}
	if replace && len(m.games.GamesOf(player.Name)) > 1 {
		return nil, "You have several games in progress. Play them on a newer client"
	}
	// single-session: a new text login replaces the old connection.
	if replace && !m.config.AllowMultipleSessions {
		old = player.Clients()
	}
	if len(old) > 0 {
		for _, c := range old {
			c.Send(protocol.ServerMessage{Text: "You've logged in from another window. Disconnecting"})
			c.Disconnect()
		}
		deadline := time.After(kickWait)
		for _, c := range old {
			select {
			case <-c.Done():
			case <-deadline:
			}
		}
	}
	m.players.Attach(player, session)
	session.player.Store(player)
	return player, ""
}

// Notice sends an announcement to everyone logged in.
func (m *Manager) Notice(text string) {
	for _, s := range m.readySessions() {
		s.Send(protocol.Notice{Text: text})
	}
}

// Broadcast sends an admin's broadcast to everyone logged in: the line as
// given to text clients, session.notice to JSON ones.
func (m *Manager) Broadcast(line string) {
	for _, s := range m.readySessions() {
		s.Send(protocol.RawLine{Text: line})
	}
}

// readySessions returns the sessions that have finished logging in.
func (m *Manager) readySessions() []*Session {
	var out []*Session
	for _, s := range m.snapshot() {
		if s.ready.Load() {
			out = append(out, s)
		}
	}
	return out
}

// presenceChange tells everyone who is online after a login or logout. If
// no broadcast went out in the last presenceEvery, it sends one now, as the
// server always has. Otherwise one broadcast goes out when that time is up,
// carrying every change made meanwhile.
func (m *Manager) presenceChange() {
	m.presenceVersion.Add(1)
	m.scheduleMu.Lock()
	if m.presenceDue {
		m.scheduleMu.Unlock()
		return // the broadcast that is due will carry this change
	}
	wait := m.presenceEvery - time.Since(m.lastPresence)
	if wait <= 0 {
		m.lastPresence = time.Now()
		m.scheduleMu.Unlock()
		m.sendPresence(m.readySessions())
		return
	}
	m.presenceDue = true
	m.scheduleMu.Unlock()
	time.AfterFunc(wait, func() {
		m.scheduleMu.Lock()
		m.presenceDue = false
		m.lastPresence = time.Now()
		m.scheduleMu.Unlock()
		m.sendPresence(m.readySessions())
	})
}

// sendPresence tells targets who is online, bots included (the text
// protocol leaves them out of its list), skipping any that already have
// this list.
func (m *Manager) sendPresence(targets []*Session) {
	// Held from snapshot to last send. Send only queues, so this never waits
	// on a slow client.
	m.presenceMu.Lock()
	defer m.presenceMu.Unlock()
	// Read before the registry, so the list holds at least every change
	// counted so far.
	version := m.presenceVersion.Load()
	targets = slices.DeleteFunc(targets, func(s *Session) bool { return s.presenceSeen >= version })
	for _, s := range targets {
		s.presenceSeen = version
	}
	var event protocol.Online
	for _, p := range m.players.Online() {
		event.Players = append(event.Players, protocol.OnlinePlayer{Name: p.Name, Bot: p.IsBot()})
	}
	slices.SortFunc(event.Players, func(a, b protocol.OnlinePlayer) int { return strings.Compare(a.Name, b.Name) })
	for _, s := range targets {
		s.Send(event)
	}
}
