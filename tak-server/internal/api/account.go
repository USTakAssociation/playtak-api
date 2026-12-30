package api

import (
	"errors"
	"net/http"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/auth"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/db/players"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

// caller returns the player whose access token the request carries, or
// answers 401 invalid_token.
func (s *Server) caller(w http.ResponseWriter, r *http.Request) (players.Record, bool) {
	record, err := s.auth.Authenticate(r.Context(), bearerToken(r))
	if errors.Is(err, auth.ErrAuthFailed) {
		writeError(w, http.StatusUnauthorized, "invalid_token")
		return players.Record{}, false
	}
	if err != nil {
		s.internalError(w, "authenticate", err)
		return players.Record{}, false
	}
	return record, true
}

// disconnect closes the named player's connections, if they are online.
func (s *Server) disconnect(name, message string) {
	if p := s.players.FindOnline(name); p != nil {
		p.DisconnectAll(transport.CloseRevoked, message)
	}
}

func (s *Server) requestReset(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Email    string `json:"email"`
	}
	if !decode(w, r, &body) {
		return
	}
	err := s.auth.SendResetToken(r.Context(), body.Username, body.Email, s.clientIP.IP(r))
	switch {
	case rateLimited(w, err):
	case err == nil, errors.Is(err, auth.ErrBadNameOrEmail):
		// The same answer either way, so the endpoint doesn't reveal accounts.
		w.WriteHeader(http.StatusNoContent)
	default:
		s.internalError(w, "send reset token", err)
	}
}

func (s *Server) confirmReset(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if !decode(w, r, &body) {
		return
	}
	switch err := s.auth.ResetPassword(r.Context(), body.Username, body.Token, body.Password); {
	case err == nil:
		s.disconnect(body.Username, "Your password was reset. Log in again")
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, auth.ErrInvalidPassword):
		writeError(w, http.StatusBadRequest, "invalid_password")
	case errors.Is(err, auth.ErrWrongToken):
		writeError(w, http.StatusBadRequest, "invalid_token")
	default:
		s.internalError(w, "reset password", err)
	}
}

// changePassword leaves the player's connections open: they made the
// change themselves. Their tokens are replaced by the pair it returns.
func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	me, ok := s.caller(w, r)
	if !ok {
		return
	}
	var body struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if !decode(w, r, &body) {
		return
	}
	switch err := s.auth.ChangePassword(r.Context(), me.Name, body.CurrentPassword, body.NewPassword); {
	case errors.Is(err, auth.ErrWrongPassword):
		writeError(w, http.StatusUnauthorized, "invalid_credentials")
		return
	case errors.Is(err, auth.ErrInvalidPassword):
		writeError(w, http.StatusBadRequest, "invalid_password")
		return
	case err != nil:
		s.internalError(w, "change password", err)
		return
	}
	pair, err := s.auth.IssueTokens(r.Context(), me.ID)
	if err != nil {
		s.internalError(w, "issue tokens", err)
		return
	}
	writeJSON(w, http.StatusOK, newTokenResponse(me.Name, pair))
}

// adminSetPassword follows sudo set password's rule: an admin can't set
// another admin's password, or their own.
func (s *Server) adminSetPassword(w http.ResponseWriter, r *http.Request) {
	me, ok := s.caller(w, r)
	if !ok {
		return
	}
	if !me.IsAdmin {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if !decode(w, r, &body) {
		return
	}
	target, err := s.auth.Registered(r.Context(), r.PathValue("name"))
	switch {
	case errors.Is(err, auth.ErrNoSuchPlayer):
		writeError(w, http.StatusNotFound, "not_found")
		return
	case err != nil:
		s.internalError(w, "load player", err)
		return
	case target.IsAdmin:
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	switch err := s.auth.SetPassword(r.Context(), target.Name, body.Password); {
	case err == nil:
		s.log.Info("admin set password", "admin", me.Name, "player", target.Name)
		s.disconnect(target.Name, "An admin set your password. Log in again")
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, auth.ErrInvalidPassword):
		writeError(w, http.StatusBadRequest, "invalid_password")
	default:
		s.internalError(w, "set password", err)
	}
}
