package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/ezyxip/micro/internal/access"
)

func (api *API) committee(w http.ResponseWriter, r *http.Request) {
	tournament, ok := api.read(w, r, access.Scope{TournamentID: r.PathValue("tournament")})
	if ok {
		writeJSON(w, http.StatusOK, struct {
			Members []access.CommitteeMember `json:"members"`
		}{tournament.Committee()})
	}
}

func (api *API) self(w http.ResponseWriter, r *http.Request) {
	actor, ok := api.Authenticate(w, r)
	if !ok {
		return
	}
	scope := selfScope(r)
	if tournament, ok := api.read(w, r, scope); ok {
		writeJSON(w, http.StatusOK, tournament.Permissions(actor.UserID, scope))
	}
}

func (api *API) actions(w http.ResponseWriter, r *http.Request) {
	actor, ok := api.Authenticate(w, r)
	if !ok {
		return
	}
	scope := selfScope(r)
	if tournament, ok := api.read(w, r, scope); ok {
		writeJSON(w, http.StatusOK, struct {
			Actions []access.Action `json:"actions"`
		}{tournament.Permissions(actor.UserID, scope).Actions})
	}
}

func selfScope(r *http.Request) access.Scope {
	return access.Scope{TournamentID: r.PathValue("tournament"), TeamParticipationID: r.URL.Query().Get("teamParticipationId")}
}

func (api *API) read(w http.ResponseWriter, r *http.Request, scope access.Scope) (*access.Tournament, bool) {
	if !scope.Valid() {
		problem(w, http.StatusBadRequest, "invalid_request")
		return nil, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	tournament, err := api.repository.Read(ctx, scope.TournamentID)
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "unavailable")
		return nil, false
	}
	w.Header().Set("Cache-Control", "no-store")
	return tournament, true
}
