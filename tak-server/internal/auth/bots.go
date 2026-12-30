package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/players"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/ratelimit"
)

var (
	// ErrNoSuchBot is a name that isn't a registered player with the bot role.
	ErrNoSuchBot = errors.New("no such bot")
	// ErrBotOwner is a bot or banned player trying to create a bot.
	ErrBotOwner = errors.New("bots can't own bots")
	ErrBotLimit = players.ErrBotLimit
)

// MaxBotLimit is the most bots a moderator can let one player create.
const MaxBotLimit = 20

// CreateBot registers a bot named name, owned by owner, and gives it an API
// key. It takes the owner's email, so the owner can reset its password, and
// a random password nobody is sent: the bot logs in with the key. Each
// client IP shares the registration limit.
func (s *Service) CreateBot(ctx context.Context, owner players.Record, name, ip string) (players.Record, string, players.APIKey, error) {
	if owner.IsBot || owner.IsBanned {
		return players.Record{}, "", players.APIKey{}, ErrBotOwner
	}
	if err := s.allow(s.limits.registerByIP, "registrations per IP", ratelimit.IPKey(ip)); err != nil {
		return players.Record{}, "", players.APIKey{}, err
	}
	switch {
	case !ValidUsername(name):
		return players.Record{}, "", players.APIKey{}, ErrInvalidUsername
	case strings.Contains(strings.ToLower(name), "guest"):
		return players.Record{}, "", players.APIKey{}, ErrGuestName
	}
	hash, err := hashPassword(newTemporaryPassword())
	if err != nil {
		return players.Record{}, "", players.APIKey{}, fmt.Errorf("create bot %s: %w", name, err)
	}
	record, err := s.players.CreateBot(ctx, name, owner.Email, hash, owner.ID, owner.BotLimit)
	if errors.Is(err, players.ErrNameTaken) {
		err = ErrNameTaken
	}
	if err != nil {
		return players.Record{}, "", players.APIKey{}, err
	}
	key, k, err := s.CreateKey(ctx, record.ID)
	if err != nil {
		// The bot exists; the owner can create its key again.
		return players.Record{}, "", players.APIKey{}, fmt.Errorf("create key for new bot %s: %w", name, err)
	}
	return record, key, k, nil
}

// SetBotLimit sets how many bots the player may create, 0 to MaxBotLimit.
func (s *Service) SetBotLimit(ctx context.Context, playerID, limit int) error {
	return s.players.SetBotLimit(ctx, playerID, limit)
}

// APIKeyPrefix starts every bot API key.
const APIKeyPrefix = "ptk_"

// Bot returns the registered bot named name, or ErrNoSuchBot.
func (s *Service) Bot(ctx context.Context, name string) (players.Record, error) {
	record, err := s.players.ByName(ctx, name)
	if errors.Is(err, players.ErrNotFound) || (err == nil && !record.IsBot) {
		return players.Record{}, ErrNoSuchBot
	}
	return record, err
}

// PlayerByID returns the registered player with this ID, banned or not.
func (s *Service) PlayerByID(ctx context.Context, id int) (players.Record, error) {
	return s.players.ByID(ctx, id)
}

// BotOwner returns the ID of the bot's owner, or 0 if it has none.
func (s *Service) BotOwner(ctx context.Context, botID int) (int, error) {
	return s.tokens.Owner(ctx, botID)
}

// BotsOwnedBy lists the bots the player owns.
func (s *Service) BotsOwnedBy(ctx context.Context, ownerID int) ([]players.OwnedBot, error) {
	return s.tokens.OwnedBy(ctx, ownerID)
}

// SetBotOwner makes ownerID the bot's owner.
func (s *Service) SetBotOwner(ctx context.Context, botID, ownerID int) error {
	return s.tokens.SetOwner(ctx, botID, ownerID)
}

// CreateKey gives the bot a new API key, replacing any old one, and returns
// the key. Only its hash is stored.
func (s *Service) CreateKey(ctx context.Context, botID int) (string, players.APIKey, error) {
	key := APIKeyPrefix + newToken()
	k := players.APIKey{Prefix: key[:8], CreatedAt: time.Now().Truncate(time.Second)}
	if err := s.tokens.SetKey(ctx, botID, hashToken(key), k.Prefix, k.CreatedAt); err != nil {
		return "", players.APIKey{}, err
	}
	return key, k, nil
}

// Key returns the bot's API key details, or players.ErrNotFound.
func (s *Service) Key(ctx context.Context, botID int) (players.APIKey, error) {
	return s.tokens.Key(ctx, botID)
}

// RevokeKey removes the bot's API key and reports whether it had one.
func (s *Service) RevokeKey(ctx context.Context, botID int) (bool, error) {
	return s.tokens.ClearKey(ctx, botID)
}

// AuthenticateKey returns the bot an API key belongs to, from a client at
// ip. A bad key, a banned bot and one without the bot role all return
// ErrAuthFailed. There is no name, so only the per-IP failure limit applies.
func (s *Service) AuthenticateKey(ctx context.Context, key, ip string) (_ players.Record, err error) {
	finish, err := s.attempt(s.limits.failuresByIP, "failed logins per IP", ratelimit.IPKey(ip), ip)
	if err != nil {
		return players.Record{}, err
	}
	defer func() { finish(errors.Is(err, ErrAuthFailed)) }()
	id, err := s.tokens.ByKeyHash(ctx, hashToken(key))
	if errors.Is(err, players.ErrNotFound) {
		return players.Record{}, ErrAuthFailed
	}
	if err != nil {
		return players.Record{}, err
	}
	record, err := s.ActivePlayer(ctx, id)
	if err != nil {
		return players.Record{}, err
	}
	if !record.IsBot {
		return players.Record{}, ErrAuthFailed
	}
	if err := s.tokens.TouchKey(ctx, id, time.Now()); err != nil {
		s.log.Error("touch api key", "player", record.Name, "err", err)
	}
	return record, nil
}
