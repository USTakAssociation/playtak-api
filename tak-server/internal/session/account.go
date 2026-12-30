package session

import (
	"context"
	"errors"
	"slices"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/auth"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/players"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/online"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

// Client versions too old to work with the current text protocol.
var retiredClients = map[string]bool{
	"TreffnonX-08.09.16": true,
	"TakWeb-16.05.26":    true,
}

func (s *Session) clientName(command protocol.ClientName) {
	s.log.Debug("client software", "client", command.Name)
	if retiredClients[command.Name] {
		s.Send(protocol.Shout{From: "Server", Text: "Your Playtak client is unfortunately no longer compatible. Please go to https://www.playtak.com in order to play."})
		return
	}
	s.Send(protocol.OK{})
}

// Login message order matches the Java server: a guest's game is resumed
// before their Welcome, a registered player's after Welcome and Is Mod; then
// come the seek list, the game list and the presence update.
func (s *Session) loginGuest(ctx context.Context, command protocol.LoginGuest) {
	// The same token always gives the same guest, so no need to acquire
	// under the lock.
	guest := s.manager.players.Guest(command.Token)
	p, refused := s.manager.bind(s, guest.Name, true, func() *online.Player { return guest })
	if refused != "" {
		s.refuseText(refused)
		return
	}
	s.log.Info("guest logged in", "player", p.Name)
	s.resumeGame(ctx, p)
	s.Send(protocol.LoggedIn{Name: p.Name})
	s.subscribe()
}

func (s *Session) login(ctx context.Context, command protocol.Login) {
	record, err := s.manager.auth.Login(ctx, command.Name, command.Password, s.ip())
	// A rate-limited login looks like any other failure to old clients.
	if errors.Is(err, auth.ErrAuthFailed) || errors.Is(err, auth.ErrRateLimited) {
		s.Send(protocol.AuthFailure{})
		return
	}
	if err != nil {
		s.fail("login", err)
		return
	}
	p, refused := s.manager.bind(s, record.Name, true, func() *online.Player {
		// Read again under the lock: this login may have waited for another,
		// and the record it started with mustn't undo a gag, ban or role
		// change made meanwhile.
		record, err = s.manager.auth.ActivePlayer(ctx, record.ID)
		if err != nil {
			return nil
		}
		return s.manager.players.Acquire(record)
	})
	if errors.Is(err, auth.ErrAuthFailed) {
		s.Send(protocol.AuthFailure{}) // banned, or the account is gone
		return
	}
	if err != nil {
		s.fail("login", err)
		return
	}
	if refused != "" {
		s.refuseText(refused)
		return
	}
	s.log.Info("logged in", "player", p.Name)
	s.Send(protocol.LoggedIn{Name: p.Name})
	if p.IsAdmin() || p.IsMod() {
		s.Send(protocol.IsMod{})
	}
	s.resumeGame(ctx, p)
	s.subscribe()
}

// tokenLogin logs a JSON connection in with a token from the REST API. It
// closes the player's text connections, but no JSON one, and attaches no
// game: session.welcome lists them for the client to choose.
func (s *Session) tokenLogin(ctx context.Context, command protocol.TokenLogin) error {
	authFailed := failed(protocol.CodeAuthFailed, "Unknown, expired or revoked token")
	var p *online.Player
	// Set on every attempt, so a failed key login doesn't mark a later
	// token login as a key login.
	s.keyLogin.Store(command.APIKey != "")
	if command.GuestToken != "" {
		guest := s.manager.players.GuestByToken(command.GuestToken)
		if guest == nil {
			return authFailed
		}
		p, _ = s.manager.bind(s, guest.Name, false, func() *online.Player { return guest })
	} else {
		var record players.Record
		var err error
		if command.APIKey != "" {
			// keyLogin is set above, before the player is bound, so a key
			// replaced from then on closes this connection too.
			// shortcut: a key replaced between the check and here leaves this
			// login open, until the bot reconnects; recheck after bind if it matters.
			authFailed = failed(protocol.CodeAuthFailed, "Unknown or revoked API key")
			record, err = s.manager.auth.AuthenticateKey(ctx, command.APIKey, s.ip())
		} else {
			record, err = s.manager.auth.Authenticate(ctx, command.AccessToken)
		}
		if err != nil {
			return loginError(err, authFailed)
		}
		p, _ = s.manager.bind(s, record.Name, false, func() *online.Player {
			// Read again under the lock, as login does.
			record, err = s.manager.auth.ActivePlayer(ctx, record.ID)
			if err != nil {
				return nil
			}
			return s.manager.players.Acquire(record)
		})
		if p == nil {
			return loginError(err, authFailed)
		}
	}
	s.log.Info("logged in", "player", p.Name, "guest", p.Guest, "api_key", command.APIKey != "")
	welcome := protocol.Welcome{Name: p.Name}
	for role, has := range map[string]bool{"mod": p.IsMod(), "admin": p.IsAdmin(), "bot": p.IsBot()} {
		if has {
			welcome.Roles = append(welcome.Roles, role)
		}
	}
	slices.Sort(welcome.Roles)
	welcome.Games = s.manager.games.GamesOf(p.Name)
	welcome.PrivateRooms = s.manager.chat.PrivateRooms(p.Name)
	s.Send(welcome)
	s.subscribe()
	return nil
}

// refuseText tells a text client why its login was refused, and closes it.
func (s *Session) refuseText(reason string) {
	s.log.Info("text login refused", "reason", reason)
	s.Send(protocol.ServerMessage{Text: reason})
	s.quitting.Store(true)
	s.conn.Close(transport.CloseNormal)
}

func loginError(err, authFailed error) error {
	if errors.Is(err, auth.ErrAuthFailed) {
		return authFailed
	}
	return err
}

func (s *Session) subscribe() {
	s.manager.seeks.Subscribe(s)
	s.manager.games.Subscribe(s)
	s.ready.Store(true)
	// Counted first, so the list this session gets at once includes it and
	// the next broadcast skips it. Everyone else hears with that broadcast.
	s.manager.presenceChange()
	s.manager.sendPresence([]*Session{s})
}

// resumeGame replays the player's game in progress, if any, to this text
// session. A text login is refused while the player has more than one.
func (s *Session) resumeGame(ctx context.Context, p *online.Player) {
	for _, g := range s.manager.games.ForPlayer(p.Name) {
		if s.Level() < g.Info().RequiredLevel() {
			// The game stays in progress: the player is away on it until a
			// newer client attaches.
			s.Send(protocol.ServerMessage{Text: "You have a game in progress that needs a newer client"})
			continue
		}
		if err := g.Reconnected(ctx, p, s); err != nil {
			s.log.Error("resume game", "player", p.Name, "game", g.ID(), "err", err)
		}
	}
}

func (s *Session) register(ctx context.Context, command protocol.Register) {
	record, err := s.manager.auth.Register(ctx, command.Name, command.Email, s.ip())
	var reason protocol.RegistrationError
	switch {
	case err == nil:
		s.log.Info("registered", "player", record.Name)
		s.Send(protocol.Registered{Name: record.Name})
		return
	case errors.Is(err, auth.ErrInvalidUsername), errors.Is(err, auth.ErrInvalidEmail):
		reason = protocol.RegistrationMalformed
	case errors.Is(err, auth.ErrGuestName):
		reason = protocol.RegistrationGuestName
	case errors.Is(err, auth.ErrNameTaken):
		reason = protocol.RegistrationNameTaken
	case errors.Is(err, auth.ErrRateLimited):
		reason = protocol.RegistrationRateLimited
	default:
		s.log.Error("register", "err", err)
		reason = protocol.RegistrationServerError
	}
	s.Send(protocol.RegistrationFailed{Reason: reason})
}

func (s *Session) sendResetToken(ctx context.Context, command protocol.SendResetToken) {
	switch err := s.manager.auth.SendResetToken(ctx, command.Name, command.Email, s.ip()); {
	case err == nil:
		s.Send(protocol.ResetTokenSent{})
	case errors.Is(err, auth.ErrBadNameOrEmail):
		s.Send(protocol.ResetTokenFailed{Reason: protocol.ResetTokenBadNameOrEmail})
	case errors.Is(err, auth.ErrRateLimited):
		s.Send(protocol.ResetTokenFailed{Reason: protocol.ResetTokenRateLimited})
	default:
		s.fail("send reset token", err)
	}
}

func (s *Session) resetPassword(ctx context.Context, command protocol.ResetPassword) {
	switch err := s.manager.auth.ResetPassword(ctx, command.Name, command.Token, command.Password); {
	case err == nil:
		s.Send(protocol.PasswordReset{})
	case errors.Is(err, auth.ErrWrongToken):
		s.Send(protocol.PasswordResetFailed{Reason: protocol.ResetPasswordWrongToken})
	default:
		s.fail("reset password", err)
	}
}

func (s *Session) changePassword(ctx context.Context, p *online.Player, command protocol.ChangePassword) {
	if p.Guest {
		s.Send(protocol.WrongPassword{})
		return
	}
	switch err := s.manager.auth.ChangePassword(ctx, p.Name, command.Old, command.New); {
	case err == nil:
		s.Send(protocol.PasswordChanged{})
	case errors.Is(err, auth.ErrWrongPassword):
		s.Send(protocol.WrongPassword{})
	default:
		s.fail("change password", err)
	}
}
