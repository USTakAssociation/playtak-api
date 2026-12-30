package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"math"
	"net/http"
	"slices"
	"strings"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/auth"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/online"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/seek"
)

// seekDTO is the JSON form of a seek. Field names match the Java server's so
// existing clients (the tournament service) keep working.
type seekDTO struct {
	ID                   int     `json:"id"`
	PNTID                *int    `json:"pntId"`
	Creator              string  `json:"creator"`
	Opponent             *string `json:"opponent"`
	TimeContingent       int     `json:"timeContingent"`
	TimeIncrement        int     `json:"timeIncrement"`
	ExtraTimeTriggerMove int     `json:"extraTimeTriggerMove"`
	ExtraTimeAmount      int     `json:"extraTimeAmount"`
	IncrementScales      bool    `json:"incrementScales"`
	Opening              string  `json:"opening"`
	Komi                 float64 `json:"komi"` // in flats
	BoardSize            int     `json:"boardSize"`
	Capstones            int     `json:"capstones"`
	Pieces               int     `json:"pieces"`
	Unrated              bool    `json:"unrated"`
	Tournament           bool    `json:"tournament"`
	Color                string  `json:"color"` // WHITE, BLACK or ANY
}

var colorNames = map[protocol.Color]string{protocol.AnyColor: "ANY", protocol.White: "WHITE", protocol.Black: "BLACK"}

func newSeekDTO(openSeek seek.Seek) seekDTO {
	response := seekDTO{
		ID:                   openSeek.ID,
		Creator:              openSeek.Creator,
		TimeContingent:       openSeek.Time,
		TimeIncrement:        openSeek.Increment,
		ExtraTimeTriggerMove: openSeek.ExtraTimeTrigger,
		ExtraTimeAmount:      openSeek.ExtraTimeAmount,
		IncrementScales:      openSeek.IncrementScales,
		Opening:              openSeek.Opening.PTN(),
		Komi:                 float64(openSeek.Komi) / 2,
		BoardSize:            openSeek.Size,
		Capstones:            openSeek.Capstones,
		Pieces:               openSeek.Pieces,
		Unrated:              openSeek.Unrated,
		Tournament:           openSeek.Tournament,
		Color:                colorNames[openSeek.Color],
	}
	if openSeek.PNTID != 0 {
		response.PNTID = &openSeek.PNTID
	}
	if openSeek.Opponent != "" {
		response.Opponent = &openSeek.Opponent
	}
	return response
}

func (d seekDTO) settings() (protocol.GameSettings, bool) {
	settings := protocol.GameSettings{
		Size:             d.BoardSize,
		Time:             d.TimeContingent,
		Increment:        d.TimeIncrement,
		IncrementScales:  d.IncrementScales,
		Komi:             int(math.Round(d.Komi * 2)),
		Pieces:           d.Pieces,
		Capstones:        d.Capstones,
		Unrated:          d.Unrated,
		Tournament:       d.Tournament,
		ExtraTimeTrigger: d.ExtraTimeTriggerMove,
		ExtraTimeAmount:  d.ExtraTimeAmount,
	}
	if strings.EqualFold(d.Opening, protocol.OpeningDoubleBlackStack.PTN()) {
		settings.Opening = protocol.OpeningDoubleBlackStack
	}
	switch d.Color {
	case "", "ANY":
	case "WHITE":
		settings.Color = protocol.White
	case "BLACK":
		settings.Color = protocol.Black
	default:
		return settings, false
	}
	return settings, true
}

func (s *Server) listSeeks(w http.ResponseWriter, r *http.Request) {
	seeks := s.seeks.List()
	out := make([]seekDTO, len(seeks))
	for i, openSeek := range seeks {
		out[i] = newSeekDTO(openSeek)
	}
	writeJSON(w, http.StatusOK, out)
}

// createSeek posts a seek on behalf of an online player, for services such as
// tournament scheduling. It requires the service API key.
func (s *Server) createSeek(w http.ResponseWriter, r *http.Request) {
	if !s.isService(r) {
		writeError(w, http.StatusUnauthorized, "invalid_service_key")
		return
	}
	var body seekDTO
	if !decode(w, r, &body) {
		return
	}
	settings, ok := body.settings()
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_color")
		return
	}

	player := s.players.Lookup(body.Creator)
	if player == nil || !player.Online() {
		writeError(w, http.StatusNotFound, "creator_not_online")
		return
	}
	// The seek belongs to one of the creator's sessions: the most recent one
	// that can display it.
	clients := player.Clients()
	slices.Reverse(clients)
	var owner seek.Listener
	for _, c := range clients {
		if c.Level() >= settings.RequiredLevel() {
			owner = c
			break
		}
	}
	if owner == nil {
		writeError(w, http.StatusUnprocessableEntity, "incompatible_protocol")
		return
	}

	opponent := ""
	if body.Opponent != nil {
		opponent = *body.Opponent
	}
	if strings.EqualFold(opponent, player.Name) { // nobody could accept it
		writeError(w, http.StatusBadRequest, "invalid_opponent")
		return
	}
	if settings.Tournament {
		allowed, err := s.tournamentPlayers(r.Context(), player, opponent)
		if err != nil {
			s.internalError(w, "check tournament players", err)
			return
		}
		if !allowed {
			writeError(w, http.StatusUnprocessableEntity, "tournament_not_allowed")
			return
		}
	}
	pntID := 0
	if body.PNTID != nil {
		pntID = *body.PNTID
	}
	rating := 0
	if s.Ratings != nil {
		var err error
		if rating, err = s.Ratings.Rating(r.Context(), player); err != nil {
			s.internalError(w, "creator rating", err)
			return
		}
	}
	request := seek.Request{
		Creator: player.Name, Bot: player.IsBot(), Unrated: player.IsUnrated(), Rating: rating, Opponent: opponent, Settings: settings, PNTID: pntID,
	}
	// A JSON player can have several seeks; Post replaces the owner's seek,
	// as a text client's new seek does.
	post := s.seeks.Post
	if owner.JSON() {
		post = s.seeks.Create
	}
	created, err := post(owner, request)
	if errors.Is(err, seek.ErrIncompatible) {
		writeError(w, http.StatusUnprocessableEntity, "incompatible_protocol")
		return
	}
	if err != nil {
		s.internalError(w, "post seek", err)
		return
	}
	writeJSON(w, http.StatusOK, newSeekDTO(created))
}

// tournamentPlayers reports whether creator and opponent (if any) may play
// a tournament game: guests and bots may not.
func (s *Server) tournamentPlayers(ctx context.Context, creator *online.Player, opponent string) (bool, error) {
	if creator.Guest || creator.IsBot() {
		return false, nil
	}
	if opponent == "" {
		return true, nil
	}
	if p := s.players.Lookup(opponent); p != nil {
		return !p.Guest && !p.IsBot(), nil
	}
	record, err := s.auth.Registered(ctx, opponent)
	if errors.Is(err, auth.ErrNoSuchPlayer) {
		// A guest who left is refused; an unknown name is left to fail as
		// any seek for a missing opponent does.
		return !protocol.IsGuestName(opponent), nil
	}
	return err == nil && !record.IsBot, err
}

func (s *Server) isService(r *http.Request) bool {
	token := bearerToken(r)
	return s.serviceKey != "" && token != "" &&
		subtle.ConstantTimeCompare([]byte(token), []byte(s.serviceKey)) == 1
}
