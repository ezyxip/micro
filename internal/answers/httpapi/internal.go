package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/ezyxip/micro/internal/answers"
)

const referencePath = "/internal/v1/tournaments/{tournament}/team-participations/{team}/check-versions/{version}"

func (api API) RegisterInternal(mux *http.ServeMux) {
	mux.HandleFunc("GET "+referencePath, api.reference)
}

func (api API) reference(w http.ResponseWriter, r *http.Request) {
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.VerifiedChains[0]) == 0 ||
		r.TLS.VerifiedChains[0][0].VerifyHostname("appeals") != nil {
		problem(w, http.StatusForbidden, "forbidden")
		return
	}
	tournament, team, version := r.PathValue("tournament"), r.PathValue("team"), r.PathValue("version")
	if !answers.ValidID(tournament) || !answers.ValidID(team) || !answers.ValidID(version) {
		problem(w, http.StatusBadRequest, "invalid_request")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	ref, err := api.Versions.CheckReference(ctx, tournament, team, version)
	if errors.Is(err, answers.ErrNotFound) {
		problem(w, http.StatusNotFound, "check_version_not_found")
		return
	}
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "unavailable")
		return
	}
	writeJSON(w, http.StatusOK, ref)
}
