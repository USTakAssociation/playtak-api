// Package moderation runs moderator and admin ("sudo") commands: gagging,
// kicking and banning players, changing roles and accounts, and server
// announcements.
package moderation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/auth"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/players"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/online"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

type Store interface {
	ByNameFold(ctx context.Context, name string) (players.Record, error)
	SetFlag(ctx context.Context, name string, flag players.Flag, on bool) error
	Flagged(ctx context.Context, flag players.Flag) ([]string, error)
}

type Accounts interface {
	SetPassword(ctx context.Context, name, password string) error
	RevokeAll(ctx context.Context, name string) (int64, error)
	RevokeKey(ctx context.Context, botID int) (bool, error)
	BotsOwnedBy(ctx context.Context, ownerID int) ([]players.OwnedBot, error)
}

type Games interface {
	Forfeit(ctx context.Context, name string) (bool, error)
}

type Mailer interface {
	Send(ctx context.Context, to, subject, body string) error
}

// Result is what a command produced: lines for the person who ran it, and
// a raw protocol line for everyone, if any. Code, Usernames and Changed are
// the same outcome as data, for the JSON protocol's acks and errors.
type Result struct {
	Replies   []string
	Broadcast string
	Code      protocol.Code // "" on success, including "already done"
	Usernames []string      // list: the players, sorted
	Changed   bool          // set_role: false if the player already had it
}

type Service struct {
	store    Store
	accounts Accounts
	games    Games
	registry *online.Registry
	mail     Mailer
	log      *slog.Logger
}

func NewService(store Store, accounts Accounts, games Games, registry *online.Registry, mail Mailer,
	log *slog.Logger) *Service {
	return &Service{store: store, accounts: accounts, games: games, registry: registry, mail: mail, log: log}
}

// rank orders authority: a moderator acts on players, an admin on players
// and moderators, and nobody on their own rank or above, including
// themselves.
type rank int

const (
	rankPlayer rank = iota
	rankMod
	rankAdmin
)

func rankOf(admin, moderator bool) rank {
	switch {
	case admin:
		return rankAdmin
	case moderator:
		return rankMod
	}
	return rankPlayer
}

// Actor is the moderator or admin running a command. They need not be
// online: REST callers act with only an access token.
type Actor struct {
	Name       string
	Admin, Mod bool
}

// ActorOf is the online player p as an actor.
func ActorOf(p *online.Player) Actor { return Actor{Name: p.Name, Admin: p.IsAdmin(), Mod: p.IsMod()} }

// Allowed reports whether a may use moderation commands at all.
func (a Actor) Allowed() bool { return a.rank() >= rankMod }

func (a Actor) rank() rank { return rankOf(a.Admin, a.Mod) }

// Outranks reports whether a may act on b: nobody acts on their own rank or
// above, including themselves.
func (a Actor) Outranks(b Actor) bool { return a.rank() > b.rank() }

// Allowed reports whether p may use sudo at all.
func Allowed(p *online.Player) bool { return ActorOf(p).Allowed() }

const (
	noSuchPlayer = "No such player"
	noRights     = "You don't have rights"
	denied       = "Permission denied"
	serverError  = "Server error, please try again later"
)

// Run carries out command for actor, who must be Allowed.
func (s *Service) Run(ctx context.Context, actor Actor, command protocol.Sudo) Result {
	r := s.run(ctx, actor, command)
	s.log.Info("sudo", "by", actor.Name, "command", command.Text, "result", strings.Join(r.Replies, "; "), "broadcast", r.Broadcast)
	return r
}

func (s *Service) run(ctx context.Context, actor Actor, command protocol.Sudo) Result {
	me := actor.rank()
	switch command.Action {
	case protocol.SudoGag, protocol.SudoUngag:
		return s.gag(ctx, me, command.Name, command.Action == protocol.SudoGag)
	case protocol.SudoKick:
		return s.kick(me, command.Name)
	case protocol.SudoBan:
		return s.ban(ctx, me, command.Name, command.Arg)
	case protocol.SudoUnban:
		return s.unban(ctx, me, command.Name)
	case protocol.SudoList:
		return s.list(ctx, command.Arg)
	case protocol.SudoUnknown:
		return refuse(protocol.CodeUnknownCommand, "Command not found")
	}

	// Admin only from here on.
	if me < rankAdmin {
		return refuse(protocol.CodePermissionDenied, denied)
	}
	switch command.Action {
	case protocol.SudoBroadcast:
		// Sent as a raw protocol line, as the Java server did: admins use it
		// for Message, Error:, Shout, ShoutRoom and Tell announcements.
		return Result{Broadcast: command.Arg}
	case protocol.SudoMod, protocol.SudoUnmod:
		return s.setRole(ctx, actor, command.Name, players.FlagMod, command.Action == protocol.SudoMod, "moderator")
	case protocol.SudoAdmin, protocol.SudoUnadmin:
		return s.setRole(ctx, actor, command.Name, players.FlagAdmin, command.Action == protocol.SudoAdmin, "admin")
	case protocol.SudoBot, protocol.SudoUnbot:
		return s.setRole(ctx, actor, command.Name, players.FlagBot, command.Action == protocol.SudoBot, "bot")
	case protocol.SudoSetPassword:
		return s.setPassword(ctx, me, command.Name, command.Arg)
	case protocol.SudoRevoke:
		return s.revoke(ctx, me, command.Name)
	}
	return refuse(protocol.CodeUnknownCommand, "Command not found")
}

func reply(lines ...string) Result { return Result{Replies: lines} }

// refuse is a command that failed for code, with the line the text
// protocol has always shown.
func refuse(code protocol.Code, line string) Result {
	return Result{Replies: []string{line}, Code: code}
}

var (
	noSuchPlayerResult = refuse(protocol.CodeNotFound, noSuchPlayer)
	noRightsResult     = refuse(protocol.CodePermissionDenied, noRights)
	serverErrorResult  = refuse(protocol.CodeServerError, serverError)
)

// registered looks a registered player up by name, ignoring case. If
// there's no such player or the lookup failed, it returns false and the
// result to give instead.
func (s *Service) registered(ctx context.Context, name string) (players.Record, Result, bool) {
	record, err := s.store.ByNameFold(ctx, name)
	if errors.Is(err, players.ErrNotFound) {
		return record, noSuchPlayerResult, false
	}
	if err != nil {
		s.log.Error("sudo player lookup", "player", name, "err", err)
		return record, serverErrorResult, false
	}
	return record, Result{}, true
}

// Lookup returns the registered player named name, ignoring case, as every
// moderation command matches names, or players.ErrNotFound.
func (s *Service) Lookup(ctx context.Context, name string) (players.Record, error) {
	return s.store.ByNameFold(ctx, name)
}

// SetRated sets whether the rating job rates the player's games.
func (s *Service) SetRated(ctx context.Context, actor Actor, record players.Record, rated bool) error {
	if err := s.setFlag(ctx, record, players.FlagUnrated, !rated); err != nil {
		return err
	}
	s.log.Info("set rated", "by", actor.Name, "player", record.Name, "rated", rated)
	return nil
}

// setFlag saves flag for record and updates them in memory if they're
// online, from a fresh load: the caller's copy may predate other changes.
func (s *Service) setFlag(ctx context.Context, record players.Record, flag players.Flag, on bool) error {
	if err := s.store.SetFlag(ctx, record.Name, flag, on); err != nil {
		return err
	}
	if fresh, err := s.store.ByNameFold(ctx, record.Name); err == nil {
		record = fresh
	} else { // the change is saved: show at least this flag
		s.log.Error("reload player after setting flag", "player", record.Name, "flag", flag, "err", err)
		switch flag {
		case players.FlagGagged:
			record.IsGagged = on
		case players.FlagBanned:
			record.IsBanned = on
		case players.FlagMod:
			record.IsMod = on
		case players.FlagAdmin:
			record.IsAdmin = on
		case players.FlagBot:
			record.IsBot = on
		case players.FlagUnrated:
			record.Unrated = on
		}
	}
	s.registry.Refresh(record)
	return nil
}

func (s *Service) gag(ctx context.Context, me rank, name string, on bool) Result {
	// An online guest has no record; anyone else is looked up so they can be
	// gagged while offline.
	if p := s.registry.FindOnline(name); p != nil && p.Guest {
		if rankPlayer >= me {
			return noRightsResult
		}
		if p.IsGagged() == on {
			return reply(alreadyGagged(on))
		}
		p.SetGagged(on)
		return reply(p.Name + gagged(on))
	}
	record, fail, ok := s.registered(ctx, name)
	if !ok {
		return fail
	}
	if rankOf(record.IsAdmin, record.IsMod) >= me {
		return noRightsResult
	}
	if record.IsGagged == on {
		return reply(alreadyGagged(on))
	}
	if err := s.setFlag(ctx, record, players.FlagGagged, on); err != nil {
		s.log.Error("set gag", "player", record.Name, "err", err)
		return serverErrorResult
	}
	return reply(record.Name + gagged(on))
}

func gagged(on bool) string {
	if on {
		return " gagged"
	}
	return " ungagged"
}

func alreadyGagged(on bool) string {
	if on {
		return "Player is already gagged"
	}
	return "Player is not gagged"
}

func (s *Service) kick(me rank, name string) Result {
	p := s.registry.FindOnline(name)
	if p == nil {
		return refuse(protocol.CodeNotFound, "Player not logged in")
	}
	if rankOf(p.IsAdmin(), p.IsMod()) >= me {
		return noRightsResult
	}
	p.DisconnectAll(transport.CloseKicked, "A moderator kicked you")
	return reply(p.Name + " kicked")
}

func (s *Service) ban(ctx context.Context, me rank, name, reason string) Result {
	if p := s.registry.FindOnline(name); p != nil && p.Guest {
		return refuse(protocol.CodePermissionDenied, "Guests can't be banned, use kick")
	}
	record, fail, ok := s.registered(ctx, name)
	if !ok {
		return fail
	}
	if rankOf(record.IsAdmin, record.IsMod) >= me {
		return noRightsResult
	}
	if record.IsBanned {
		return reply("Player is already banned")
	}
	if err := s.setFlag(ctx, record, players.FlagBanned, true); err != nil {
		s.log.Error("set ban", "player", record.Name, "err", err)
		return serverErrorResult
	}
	out := s.banned(ctx, record, reason)
	if record.Email != "" {
		go func() {
			body := record.Name + ",\nYou have been banned from playtak.com!\nReason: " + reason
			if err := s.mail.Send(context.WithoutCancel(ctx), record.Email, "PlayTak.com Ban Notice", body); err != nil {
				s.log.Error("send ban notice", "player", record.Name, "err", err)
			}
		}()
	}
	// The owner's bots are banned with them. A bot shares its owner's email,
	// so it gets no notice of its own. Unban doesn't reach the bots.
	bots, err := s.accounts.BotsOwnedBy(ctx, record.ID)
	if err != nil {
		s.log.Error("list banned player's bots", "player", record.Name, "err", err)
	}
	for _, b := range bots {
		bot, err := s.store.ByNameFold(ctx, b.Name)
		if err != nil {
			s.log.Error("load banned player's bot", "player", record.Name, "bot", b.Name, "err", err)
			continue
		}
		if bot.IsBanned || rankOf(bot.IsAdmin, bot.IsMod) >= me {
			continue
		}
		if err := s.setFlag(ctx, bot, players.FlagBanned, true); err != nil {
			s.log.Error("set ban on bot", "player", record.Name, "bot", bot.Name, "err", err)
			continue
		}
		out = append(out, s.banned(ctx, bot, reason)...)
	}
	return reply(out...)
}

// banned tidies up after a ban: it revokes the player's tokens, ends their
// game and disconnects them. It returns the reply lines.
func (s *Service) banned(ctx context.Context, record players.Record, reason string) []string {
	if _, err := s.accounts.RevokeAll(ctx, record.Name); err != nil {
		s.log.Error("revoke tokens of banned player", "player", record.Name, "err", err)
	}
	if _, err := s.games.Forfeit(ctx, record.Name); err != nil {
		s.log.Error("end banned player's game", "player", record.Name, "err", err)
	}
	var out []string
	if p := s.registry.FindOnline(record.Name); p != nil {
		p.DisconnectAll(transport.CloseBanned, "You have been banned. Reason: "+reason)
		out = append(out, record.Name+" kicked")
	}
	return append(out, record.Name+" banned")
}

func (s *Service) unban(ctx context.Context, me rank, name string) Result {
	record, fail, ok := s.registered(ctx, name)
	if !ok {
		return fail
	}
	if rankOf(record.IsAdmin, record.IsMod) >= me {
		return noRightsResult
	}
	if !record.IsBanned {
		return reply("Player is not banned")
	}
	if err := s.setFlag(ctx, record, players.FlagBanned, false); err != nil {
		s.log.Error("clear ban", "player", record.Name, "err", err)
		return serverErrorResult
	}
	return reply(record.Name + " unbanned")
}

var listFlags = map[string]players.Flag{
	"gag":   players.FlagGagged,
	"mod":   players.FlagMod,
	"ban":   players.FlagBanned,
	"admin": players.FlagAdmin,
}

func (s *Service) list(ctx context.Context, group string) Result {
	var names []string
	if group == "online" {
		for _, p := range s.registry.Online() {
			names = append(names, p.Name)
		}
	} else {
		flag, ok := listFlags[group]
		if !ok {
			return refuse(protocol.CodeInvalidField, "command not found")
		}
		var err error
		if names, err = s.store.Flagged(ctx, flag); err != nil {
			s.log.Error("list players", "group", group, "err", err)
			return serverErrorResult
		}
		if group == "gag" { // gagged guests aren't in the database
			for _, p := range s.registry.Online() {
				if p.Guest && p.IsGagged() {
					names = append(names, p.Name)
				}
			}
		}
	}
	slices.SortFunc(names, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	r := reply("[" + strings.Join(names, ", ") + "]")
	r.Usernames = names
	return r
}

func (s *Service) setRole(ctx context.Context, actor Actor, name string, flag players.Flag, on bool, role string) Result {
	record, fail, ok := s.registered(ctx, name)
	if !ok {
		return fail
	}
	if strings.EqualFold(record.Name, actor.Name) {
		return refuse(protocol.CodePermissionDenied, "You can't change your own roles")
	}
	// As for every other command, nobody acts on their own rank or above, so
	// one admin can't demote another; that takes a database change.
	if rankOf(record.IsAdmin, record.IsMod) >= actor.rank() {
		return noRightsResult
	}
	has := map[players.Flag]bool{players.FlagMod: record.IsMod, players.FlagAdmin: record.IsAdmin, players.FlagBot: record.IsBot}[flag]
	article := "a "
	if role == "admin" {
		article = "an "
	}
	switch {
	case on && has:
		return reply(record.Name + " is already " + article + role)
	case !on && !has:
		return reply(record.Name + " is not " + article + role)
	}
	if err := s.setFlag(ctx, record, flag, on); err != nil {
		s.log.Error("set role", "player", record.Name, "role", role, "err", err)
		return serverErrorResult
	}
	if flag == players.FlagBot && !on {
		// Only bots have keys. The owner is kept, for if the role comes back.
		if had, err := s.accounts.RevokeKey(ctx, record.ID); err != nil {
			s.log.Error("revoke api key", "player", record.Name, "err", err)
		} else if p := s.registry.FindOnline(record.Name); had && p != nil {
			p.DisconnectKeyLogins(transport.CloseAPIKeyRevoked, "The bot role was removed, so its API key was revoked")
		}
	}
	r := reply(fmt.Sprintf("Removed %s as %s", record.Name, role))
	if on {
		r = reply(fmt.Sprintf("Added %s as %s", record.Name, role))
	}
	r.Changed = true
	return r
}

func (s *Service) setPassword(ctx context.Context, me rank, name, password string) Result {
	record, fail, ok := s.registered(ctx, name)
	if !ok {
		return fail
	}
	if rankOf(record.IsAdmin, record.IsMod) >= me {
		return noRightsResult
	}
	// SetPassword also revokes the player's API tokens.
	err := s.accounts.SetPassword(ctx, record.Name, password)
	if errors.Is(err, auth.ErrInvalidPassword) {
		return refuse(protocol.CodeInvalidField, "Invalid password: 6 to 50 characters, no spaces")
	}
	if err != nil {
		s.log.Error("set password", "player", record.Name, "err", err)
		return serverErrorResult
	}
	return reply("Password set")
}

func (s *Service) revoke(ctx context.Context, me rank, name string) Result {
	record, fail, ok := s.registered(ctx, name)
	if !ok {
		return fail
	}
	if rankOf(record.IsAdmin, record.IsMod) >= me {
		return noRightsResult
	}
	n, err := s.accounts.RevokeAll(ctx, record.Name)
	if err != nil {
		s.log.Error("revoke tokens", "player", record.Name, "err", err)
		return serverErrorResult
	}
	if p := s.registry.FindOnline(record.Name); p != nil {
		p.DisconnectAll(transport.CloseRevoked, "An admin revoked your tokens. Log in again")
	}
	return reply(fmt.Sprintf("Revoked %d tokens for %s", n, record.Name))
}
