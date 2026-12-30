package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/auth"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/players"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/moderation"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
)

// moderator returns the caller as a moderation actor, or answers 403 if they
// are neither a moderator nor an admin.
func (s *Server) moderator(w http.ResponseWriter, r *http.Request) (moderation.Actor, bool) {
	me, ok := s.caller(w, r)
	if !ok {
		return moderation.Actor{}, false
	}
	actor := moderation.Actor{Name: me.Name, Admin: me.IsAdmin, Mod: me.IsMod}
	if !actor.Allowed() {
		writeError(w, http.StatusForbidden, "forbidden")
		return actor, false
	}
	return actor, true
}

// run carries out a moderation command and answers any refusal. It
// reports whether the command succeeded.
func (s *Server) run(w http.ResponseWriter, r *http.Request, actor moderation.Actor, command protocol.Sudo) (moderation.Result, bool) {
	result := s.Moderation.Run(r.Context(), actor, command)
	if result.Broadcast != "" {
		s.Sessions.Broadcast(result.Broadcast)
	}
	switch result.Code {
	case "":
		return result, true
	case protocol.CodeNotFound:
		writeError(w, http.StatusNotFound, "not_found")
	case protocol.CodePermissionDenied:
		writeError(w, http.StatusForbidden, "forbidden")
	case protocol.CodeInvalidField:
		writeError(w, http.StatusBadRequest, "invalid_field")
	default:
		s.log.Error("moderation", "command", command.Text, "result", result.Replies)
		writeError(w, http.StatusInternalServerError, "internal_error")
	}
	return result, false
}

// sudo is a moderation command, with Text for the log.
func sudo(action protocol.SudoAction, text, name, arg string) protocol.Sudo {
	return protocol.Sudo{Text: "rest " + text + " " + name, Action: action, Name: name, Arg: arg}
}

func (s *Server) kick(w http.ResponseWriter, r *http.Request) {
	if actor, ok := s.moderator(w, r); ok {
		if _, ok := s.run(w, r, actor, sudo(protocol.SudoKick, "kick", r.PathValue("name"), "")); ok {
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

func (s *Server) revoke(w http.ResponseWriter, r *http.Request) {
	if actor, ok := s.moderator(w, r); ok {
		if _, ok := s.run(w, r, actor, sudo(protocol.SudoRevoke, "revoke", r.PathValue("name"), "")); ok {
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.moderator(w, r)
	if !ok {
		return
	}
	group := r.URL.Query().Get("group")
	if !slices.Contains([]string{"gag", "mod", "admin", "ban", "online"}, group) {
		writeError(w, http.StatusBadRequest, "invalid_group")
		return
	}
	if result, ok := s.run(w, r, actor, sudo(protocol.SudoList, "list", "", group)); ok {
		writeJSON(w, http.StatusOK, map[string]any{"usernames": append([]string{}, result.Usernames...)})
	}
}

func (s *Server) broadcast(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.moderator(w, r)
	if !ok {
		return
	}
	var body struct {
		Text string `json:"text"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Text == "" || strings.ContainsAny(body.Text, "\r\n") { // text clients get one line per message
		writeError(w, http.StatusBadRequest, "invalid_text")
		return
	}
	if _, ok := s.run(w, r, actor, protocol.Sudo{Text: "rest broadcast " + body.Text, Action: protocol.SudoBroadcast, Arg: body.Text}); ok {
		w.WriteHeader(http.StatusNoContent)
	}
}

// userState is a player as the admin endpoints show them.
type userState struct {
	Name     string    `json:"name"`
	Roles    []string  `json:"roles"`
	Gagged   bool      `json:"gagged"`
	Banned   bool      `json:"banned"`
	Rated    bool      `json:"rated"`
	BotLimit int       `json:"botLimit"`
	Owner    *string   `json:"owner,omitempty"` // bots with an owner only
	Online   bool      `json:"online"`
	Changed  *[]string `json:"changed,omitempty"` // PATCH only
}

func (s *Server) state(r *http.Request, record players.Record) (userState, error) {
	st := userState{Name: record.Name, Roles: []string{}, Gagged: record.IsGagged, Banned: record.IsBanned,
		Rated: !record.Unrated, BotLimit: record.BotLimit, Online: s.players.FindOnline(record.Name) != nil}
	for role, has := range map[string]bool{"admin": record.IsAdmin, "bot": record.IsBot, "mod": record.IsMod} {
		if has {
			st.Roles = append(st.Roles, role)
		}
	}
	slices.Sort(st.Roles)
	if record.IsBot {
		var name string
		id, err := s.auth.BotOwner(r.Context(), record.ID)
		if err != nil {
			return st, err
		}
		if id != 0 {
			owner, err := s.auth.PlayerByID(r.Context(), id)
			if err != nil {
				return st, err
			}
			name = owner.Name
			st.Owner = &name
		}
	}
	return st, nil
}

// target looks up the player named in the path, answering 404 or 500.
func (s *Server) target(w http.ResponseWriter, r *http.Request) (players.Record, bool) {
	record, err := s.Moderation.Lookup(r.Context(), r.PathValue("name"))
	if errors.Is(err, players.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found")
		return record, false
	}
	if err != nil {
		s.internalError(w, "load player", err)
		return record, false
	}
	return record, true
}

func (s *Server) writeState(w http.ResponseWriter, r *http.Request, record players.Record) {
	st, err := s.state(r, record)
	if err != nil {
		s.internalError(w, "user state", err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) getUser(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.moderator(w, r); !ok {
		return
	}
	if record, ok := s.target(w, r); ok {
		s.writeState(w, r, record)
	}
}

// userPatch is the body of PATCH /v1/admin/users/{name}. Absent fields are
// left alone.
type userPatch struct {
	Gagged    *bool           `json:"gagged"`
	Banned    *bool           `json:"banned"`
	BanReason string          `json:"banReason"`
	Roles     map[string]bool `json:"roles"`
	Rated     *bool           `json:"rated"`
	BotLimit  *int            `json:"botLimit"`
	Owner     *string         `json:"owner"`
}

// patchUser checks every field, and the caller's right to change it, before
// changing anything; then applies them in a fixed order, ban last because it
// ends the player's games and closes their connections.
func (s *Server) patchUser(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.moderator(w, r)
	if !ok {
		return
	}
	var p userPatch
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields() // a misspelt field must not silently do nothing
	if err := dec.Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json")
		return
	}
	record, ok := s.target(w, r)
	if !ok {
		return
	}
	owner, ok := s.checkPatch(w, r, actor, record, p)
	if !ok {
		return
	}
	before, err := s.state(r, record)
	if err != nil {
		s.internalError(w, "user state", err)
		return
	}
	if !s.applyPatch(w, r, actor, record, p, owner) {
		return
	}
	if record, ok = s.target(w, r); !ok {
		return
	}
	after, err := s.state(r, record)
	if err != nil {
		s.internalError(w, "user state", err)
		return
	}
	changed := changedFields(p, before, after)
	after.Changed = &changed
	writeJSON(w, http.StatusOK, after)
}

// checkPatch refuses a patch with a bad field, or one the actor may not
// make, and loads the new owner if one is set. It changes nothing.
func (s *Server) checkPatch(w http.ResponseWriter, r *http.Request, actor moderation.Actor, record players.Record, p userPatch) (owner players.Record, ok bool) {
	isBot := record.IsBot
	for role, on := range p.Roles {
		if !slices.Contains([]string{"mod", "admin", "bot"}, role) {
			writeError(w, http.StatusBadRequest, "invalid_role")
			return owner, false
		}
		if role == "bot" {
			isBot = on
		}
	}
	switch {
	case p.Banned != nil && *p.Banned && (p.BanReason == "" || strings.ContainsAny(p.BanReason, "\r\n")):
		writeError(w, http.StatusBadRequest, "invalid_ban_reason")
		return owner, false
	case p.BotLimit != nil && (*p.BotLimit < 0 || *p.BotLimit > auth.MaxBotLimit || isBot):
		writeError(w, http.StatusBadRequest, "invalid_limit") // bots can't own bots
		return owner, false
	case p.Owner != nil:
		var err error
		owner, err = s.Moderation.Lookup(r.Context(), *p.Owner)
		if errors.Is(err, players.ErrNotFound) || (err == nil && (owner.IsBot || owner.IsBanned || !isBot || owner.ID == record.ID)) {
			writeError(w, http.StatusBadRequest, "invalid_owner") // a bot's owner is a player in good standing
			return owner, false
		}
		if err != nil {
			s.internalError(w, "load owner", err)
			return owner, false
		}
	}
	targetRank := moderation.Actor{Admin: record.IsAdmin, Mod: record.IsMod}
	if (len(p.Roles) > 0 && !actor.Admin) || !actor.Outranks(targetRank) {
		writeError(w, http.StatusForbidden, "forbidden")
		return owner, false
	}
	return owner, true
}

// applyPatch makes a checked patch's changes, reporting false if one failed
// (and was answered).
func (s *Server) applyPatch(w http.ResponseWriter, r *http.Request, actor moderation.Actor, record players.Record, p userPatch, owner players.Record) bool {
	name := record.Name
	setRole := func(role string, on bool) bool {
		actions := map[string][2]protocol.SudoAction{
			"mod": {protocol.SudoUnmod, protocol.SudoMod}, "admin": {protocol.SudoUnadmin, protocol.SudoAdmin}, "bot": {protocol.SudoUnbot, protocol.SudoBot},
		}[role]
		action := actions[0]
		if on {
			action = actions[1]
		}
		_, ok := s.run(w, r, actor, sudo(action, "role "+role, name, ""))
		return ok
	}
	for _, role := range []string{"mod", "admin", "bot"} {
		on, ok := p.Roles[role]
		// Making the player an admin comes last: nobody can gag or ban an
		// admin, so granting it first would refuse the rest half-applied.
		if !ok || (role == "admin" && on) {
			continue
		}
		if !setRole(role, on) {
			return false
		}
	}
	if p.Rated != nil && *p.Rated == record.Unrated {
		if err := s.Moderation.SetRated(r.Context(), actor, record, *p.Rated); err != nil {
			s.internalError(w, "set rated", err)
			return false
		}
	}
	if p.BotLimit != nil && *p.BotLimit != record.BotLimit {
		if err := s.auth.SetBotLimit(r.Context(), record.ID, *p.BotLimit); err != nil {
			s.internalError(w, "set bot limit", err)
			return false
		}
	}
	if p.Owner != nil {
		if err := s.auth.SetBotOwner(r.Context(), record.ID, owner.ID); err != nil {
			s.internalError(w, "set bot owner", err)
			return false
		}
	}
	if p.Gagged != nil && *p.Gagged != record.IsGagged {
		action := map[bool]protocol.SudoAction{true: protocol.SudoGag, false: protocol.SudoUngag}[*p.Gagged]
		if _, ok := s.run(w, r, actor, sudo(action, "gag", name, "")); !ok {
			return false
		}
	}
	if p.Banned != nil && *p.Banned != record.IsBanned {
		command := sudo(protocol.SudoUnban, "unban", name, "")
		if *p.Banned {
			command = sudo(protocol.SudoBan, "ban", name, p.BanReason)
		}
		if _, ok := s.run(w, r, actor, command); !ok {
			return false
		}
	}
	if p.Roles["admin"] && !setRole("admin", true) {
		return false
	}
	return true
}

// changedFields lists the fields the patch sent whose value changed. Only
// sent fields: removing the bot role hides the owner, but doesn't change it.
func changedFields(p userPatch, before, after userState) []string {
	changed := []string{}
	for _, f := range []struct {
		name          string
		sent          bool
		before, after any
	}{
		{"roles", len(p.Roles) > 0, before.Roles, after.Roles}, {"rated", p.Rated != nil, before.Rated, after.Rated},
		{"botLimit", p.BotLimit != nil, before.BotLimit, after.BotLimit}, {"owner", p.Owner != nil, before.Owner, after.Owner},
		{"gagged", p.Gagged != nil, before.Gagged, after.Gagged}, {"banned", p.Banned != nil, before.Banned, after.Banned},
	} {
		if f.sent && !reflect.DeepEqual(f.before, f.after) {
			changed = append(changed, f.name)
		}
	}
	return changed
}
