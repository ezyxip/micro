// Package httpapi serves the access service's public and internal routes.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ezyxip/micro/internal/access"
	"github.com/ezyxip/micro/internal/access/identity"
)

type Repository interface {
	Read(context.Context, string) (*access.Tournament, error)
	UpdateAudited(context.Context, string, access.AuditRecord, func(*access.Tournament) error) error
	RecordDenied(context.Context, string, access.AuditRecord) error
	Audit(context.Context, string, int64, int) ([]access.AuditEntry, error)
}

type Identity interface {
	Subject(context.Context, string) (string, error)
}

type API struct {
	repository Repository
	identity   Identity
}

func New(repository Repository, verifier Identity) *API {
	return &API{repository: repository, identity: verifier}
}

func (api *API) RegisterInternal(mux *http.ServeMux) {
	mux.HandleFunc("POST /internal/v1/authorize", api.authorize)
	mux.HandleFunc("PUT /internal/v1/tournaments/{tournament}/administrators/{user}", api.bootstrapAdministrator)
}

type authorizationRequest struct {
	Subject      string        `json:"subject"`
	Action       access.Action `json:"action"`
	TournamentID string        `json:"tournamentId"`
	Resource     struct {
		Kind                string `json:"kind"`
		TeamParticipationID string `json:"teamParticipationId"`
	} `json:"resource"`
}

func (api *API) authorize(w http.ResponseWriter, r *http.Request) {
	if !fromService(r, "answers", "appeals") {
		problem(w, http.StatusForbidden, "forbidden")
		return
	}
	var request authorizationRequest
	if !decode(w, r, &request) {
		return
	}
	scope := access.Scope{TournamentID: request.TournamentID, TeamParticipationID: request.Resource.TeamParticipationID}
	kind := request.Resource.Kind
	if request.Subject == "" || strings.TrimSpace(request.Subject) != request.Subject || !request.Action.Known() ||
		!scope.Valid() || (kind != "tournament" && kind != "team_participation") ||
		((kind == "team_participation") != (scope.TeamParticipationID != "")) {
		problem(w, http.StatusBadRequest, "invalid_request")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	tournament, err := api.repository.Read(ctx, scope.TournamentID)
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "unavailable")
		return
	}
	allowed := tournament.Authorize(request.Subject, request.Action, scope)
	if !allowed {
		objectID := scope.TournamentID
		if scope.TeamParticipationID != "" {
			objectID = scope.TeamParticipationID
		}
		if err := api.repository.RecordDenied(ctx, scope.TournamentID, access.AuditRecord{
			ActorID: request.Subject, ObjectType: kind, ObjectID: objectID,
			Action: string(request.Action), Reason: "missing_permission",
		}); err != nil {
			problem(w, http.StatusServiceUnavailable, "unavailable")
			return
		}
	}
	writeJSON(w, http.StatusOK, struct {
		Allowed bool `json:"allowed"`
	}{Allowed: allowed})
}

func fromService(r *http.Request, names ...string) bool {
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.VerifiedChains[0]) == 0 {
		return false
	}
	for _, name := range names {
		if r.TLS.VerifiedChains[0][0].VerifyHostname(name) == nil {
			return true
		}
	}
	return false
}

// Authenticate resolves a user identity for a public handler.
func (api *API) Authenticate(w http.ResponseWriter, r *http.Request) (access.Actor, bool) {
	if api.identity == nil {
		problem(w, http.StatusServiceUnavailable, "unavailable")
		return access.Actor{}, false
	}
	subject, err := api.identity.Subject(r.Context(), r.Header.Get("Authorization"))
	if errors.Is(err, identity.ErrUnavailable) {
		problem(w, http.StatusServiceUnavailable, "unavailable")
		return access.Actor{}, false
	}
	if err != nil || subject == "" {
		w.Header().Set("WWW-Authenticate", "Bearer")
		problem(w, http.StatusUnauthorized, "unauthorized")
		return access.Actor{}, false
	}
	return access.Actor{UserID: subject}, true
}

func decode(w http.ResponseWriter, r *http.Request, target any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
	err := decoder.Decode(target)
	if err == nil {
		err = decoder.Decode(new(any))
		if err == io.EOF {
			return true
		}
	}
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		problem(w, http.StatusRequestEntityTooLarge, "body_too_large")
		return false
	}
	problem(w, http.StatusBadRequest, "invalid_request")
	return false
}

func problem(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"code": code})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// At this point a client disconnect can only truncate the response.
	_ = json.NewEncoder(w).Encode(body)
}
