package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/ezyxip/micro/internal/answers"
	"github.com/ezyxip/micro/internal/servicehttp"
)

const referencePath = "/internal/v1/tournaments/{tournament}/team-participations/{team}/check-versions/{version}"

func (api API) RegisterInternal(mux *http.ServeMux) {
	if api.Ready != nil {
		mux.HandleFunc("GET /internal/v1/ready", func(w http.ResponseWriter, r *http.Request) {
			if !appealsPeer(r) {
				problem(w, http.StatusForbidden, "forbidden")
				return
			}
			api.Ready(w, r)
		})
	}
	mux.HandleFunc("GET "+referencePath, api.reference)
	mux.HandleFunc("PUT /internal/v1/appeal-corrections/{appealId}", api.applyAppeal)
}

func (api API) reference(w http.ResponseWriter, r *http.Request) {
	if !appealsPeer(r) {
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

func appealsPeer(r *http.Request) bool {
	return r.TLS != nil && len(r.TLS.VerifiedChains) > 0 && len(r.TLS.VerifiedChains[0]) > 0 &&
		r.TLS.VerifiedChains[0][0].VerifyHostname("appeals") == nil
}

func (api API) applyAppeal(w http.ResponseWriter, r *http.Request) {
	if !appealsPeer(r) {
		problem(w, http.StatusForbidden, "forbidden")
		return
	}
	var cmd answers.AppealCorrection
	const correctionLimit = 1 << 20
	if err := servicehttp.DecodeJSON(w, r, &cmd, correctionLimit); err != nil {
		if _, large := errors.AsType[*http.MaxBytesError](err); large {
			problem(w, http.StatusRequestEntityTooLarge, "body_too_large")
		} else {
			problem(w, http.StatusBadRequest, "invalid_request")
		}
		return
	}
	id := r.PathValue("appealId")
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	version, err := api.Corrections.ApplyAppeal(ctx, id, cmd, api.Now())
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]string{"appealId": id, "checkVersionId": version})
	case errors.Is(err, answers.ErrNotFound):
		problem(w, http.StatusNotFound, "check_version_not_found")
	case errors.Is(err, answers.ErrCheckConflict):
		problem(w, http.StatusConflict, "check_conflict")
	case invalidCorrection(err):
		problem(w, http.StatusBadRequest, "invalid_request")
	default:
		fail(w, err)
	}
}

func invalidCorrection(err error) bool {
	_, ok := errors.AsType[*answers.ValidationError](err)
	return ok
}
