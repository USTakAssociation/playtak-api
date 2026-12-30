package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/auth"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/players"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

func (s *Server) listBots(w http.ResponseWriter, r *http.Request) {
	me, ok := s.caller(w, r)
	if !ok {
		return
	}
	owned, err := s.auth.BotsOwnedBy(r.Context(), me.ID)
	if err != nil {
		s.internalError(w, "list bots", err)
		return
	}
	type bot struct {
		Name      string `json:"name"`
		HasAPIKey bool   `json:"hasApiKey"`
	}
	out := []bot{}
	for _, b := range owned {
		out = append(out, bot{b.Name, b.HasKey})
	}
	writeJSON(w, http.StatusOK, map[string]any{"bots": out, "limit": me.BotLimit})
}

func (s *Server) createBot(w http.ResponseWriter, r *http.Request) {
	me, ok := s.caller(w, r)
	if !ok {
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &body) {
		return
	}
	bot, key, k, err := s.auth.CreateBot(r.Context(), me, body.Name, s.clientIP.IP(r))
	switch {
	case rateLimited(w, err):
	case err == nil:
		s.log.Info("bot created", "bot", bot.Name, "owner", me.Name)
		writeJSON(w, http.StatusCreated, map[string]any{"name": bot.Name, "apiKey": key, "prefix": k.Prefix, "createdAt": k.CreatedAt.UTC()})
	case errors.Is(err, auth.ErrBotOwner):
		writeError(w, http.StatusForbidden, "forbidden")
	case errors.Is(err, auth.ErrInvalidUsername):
		writeError(w, http.StatusBadRequest, "invalid_username")
	case errors.Is(err, auth.ErrGuestName):
		writeError(w, http.StatusBadRequest, "guest_name")
	case errors.Is(err, auth.ErrNameTaken):
		writeError(w, http.StatusConflict, "name_taken")
	case errors.Is(err, auth.ErrBotLimit):
		writeError(w, http.StatusConflict, "bot_limit")
	default:
		s.internalError(w, "create bot", err)
	}
}

// setBotLimit is for moderators and admins. It sets how many bots a player
// may create themselves; assigning owners with setBotOwner ignores it.
func (s *Server) setBotLimit(w http.ResponseWriter, r *http.Request) {
	me, ok := s.caller(w, r)
	if !ok {
		return
	}
	if !me.IsMod && !me.IsAdmin {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	var body struct {
		Limit *int `json:"limit"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Limit == nil || *body.Limit < 0 || *body.Limit > auth.MaxBotLimit {
		writeError(w, http.StatusBadRequest, "invalid_limit")
		return
	}
	target, err := s.auth.Registered(r.Context(), r.PathValue("name"))
	if err == nil && target.IsBot {
		err = auth.ErrNoSuchPlayer // bots can't own bots
	}
	if err == nil {
		err = s.auth.SetBotLimit(r.Context(), target.ID, *body.Limit)
	}
	switch {
	case err == nil:
		s.log.Info("bot limit set", "player", target.Name, "limit", *body.Limit, "by", me.Name)
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, auth.ErrNoSuchPlayer):
		writeError(w, http.StatusNotFound, "not_found")
	default:
		s.internalError(w, "set bot limit", err)
	}
}

// managedBot returns the caller and the bot named in the path, if the caller
// is its owner, a moderator or an admin.
func (s *Server) managedBot(w http.ResponseWriter, r *http.Request) (me, bot players.Record, ok bool) {
	if me, ok = s.caller(w, r); !ok {
		return
	}
	bot, err := s.auth.Bot(r.Context(), r.PathValue("name"))
	if errors.Is(err, auth.ErrNoSuchBot) {
		writeError(w, http.StatusNotFound, "not_found")
		return me, bot, false
	}
	if err != nil {
		s.internalError(w, "load bot", err)
		return me, bot, false
	}
	if !me.IsMod && !me.IsAdmin {
		owner, err := s.auth.BotOwner(r.Context(), bot.ID)
		if err != nil {
			s.internalError(w, "load bot owner", err)
			return me, bot, false
		}
		if owner != me.ID {
			writeError(w, http.StatusForbidden, "forbidden")
			return me, bot, false
		}
	}
	return me, bot, true
}

func (s *Server) closeKeyLogins(name string, reason transport.CloseReason, message string) {
	if p := s.players.FindOnline(name); p != nil {
		p.DisconnectKeyLogins(reason, message)
	}
}

func (s *Server) createKey(w http.ResponseWriter, r *http.Request) {
	me, bot, ok := s.managedBot(w, r)
	if !ok {
		return
	}
	key, k, err := s.auth.CreateKey(r.Context(), bot.ID)
	if err != nil {
		s.internalError(w, "create api key", err)
		return
	}
	s.log.Info("api key created", "bot", bot.Name, "by", me.Name, "prefix", k.Prefix)
	s.closeKeyLogins(bot.Name, transport.CloseAPIKeyReplaced, "The bot's API key was replaced")
	writeJSON(w, http.StatusCreated, map[string]any{"apiKey": key, "prefix": k.Prefix, "createdAt": k.CreatedAt.UTC()})
}

func (s *Server) getKey(w http.ResponseWriter, r *http.Request) {
	_, bot, ok := s.managedBot(w, r)
	if !ok {
		return
	}
	k, err := s.auth.Key(r.Context(), bot.ID)
	if errors.Is(err, players.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found")
		return
	}
	if err != nil {
		s.internalError(w, "get api key", err)
		return
	}
	var body struct {
		Prefix     string     `json:"prefix"`
		CreatedAt  time.Time  `json:"createdAt"`
		LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
	}
	body.Prefix, body.CreatedAt = k.Prefix, k.CreatedAt.UTC()
	if !k.LastUsedAt.IsZero() {
		used := k.LastUsedAt.UTC()
		body.LastUsedAt = &used
	}
	writeJSON(w, http.StatusOK, body)
}

func (s *Server) deleteKey(w http.ResponseWriter, r *http.Request) {
	me, bot, ok := s.managedBot(w, r)
	if !ok {
		return
	}
	had, err := s.auth.RevokeKey(r.Context(), bot.ID)
	if err != nil {
		s.internalError(w, "revoke api key", err)
		return
	}
	if !had {
		writeError(w, http.StatusNotFound, "not_found")
		return
	}
	s.log.Info("api key revoked", "bot", bot.Name, "by", me.Name)
	s.closeKeyLogins(bot.Name, transport.CloseAPIKeyRevoked, "The bot's API key was revoked")
	w.WriteHeader(http.StatusNoContent)
}

// setBotOwner is for moderators and admins. The owner must be a registered
// player without the bot role: a bot can't own a bot.
func (s *Server) setBotOwner(w http.ResponseWriter, r *http.Request) {
	me, ok := s.caller(w, r)
	if !ok {
		return
	}
	if !me.IsMod && !me.IsAdmin {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	var body struct {
		Owner string `json:"owner"`
	}
	if !decode(w, r, &body) {
		return
	}
	bot, err := s.auth.Bot(r.Context(), r.PathValue("name"))
	if err == nil {
		var owner players.Record
		owner, err = s.auth.Registered(r.Context(), body.Owner)
		if err == nil && owner.IsBot {
			err = auth.ErrNoSuchPlayer
		}
		if err == nil {
			err = s.auth.SetBotOwner(r.Context(), bot.ID, owner.ID)
		}
		if err == nil {
			s.log.Info("bot owner set", "bot", bot.Name, "owner", owner.Name, "by", me.Name)
		}
	}
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, auth.ErrNoSuchBot), errors.Is(err, auth.ErrNoSuchPlayer):
		writeError(w, http.StatusNotFound, "not_found")
	default:
		s.internalError(w, "set bot owner", err)
	}
}
