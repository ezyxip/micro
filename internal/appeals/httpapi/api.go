// Package httpapi serves appeal submissions and commission decisions.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/ezyxip/micro/internal/appeals"
	"github.com/ezyxip/micro/internal/servicehttp"
)

var (
	ErrUnauthenticated = errors.New("unauthenticated")
	ErrForbidden       = errors.New("forbidden")
)

type Gate interface {
	Authorize(context.Context, string, string, appeals.Scope) (string, error)
}

type Decisions interface {
	Decide(context.Context, string, string, appeals.DecisionInput) (appeals.Resolution, error)
}

type DecisionTargets interface {
	DecisionTarget(context.Context, string, string) (appeals.Appeal, error)
}

type ChangeTasks interface {
	VerifyChangeTasks(context.Context, appeals.Scope, string, []appeals.Change) error
}

type API struct {
	Targets     DecisionTargets
	ChangeTasks ChangeTasks
	Intake      appeals.Intake
	Decisions   Decisions
	Views       Views
	Gate        Gate
	Now         func() time.Time
}

const path = "/v1/tournaments/{tournament}/appeals"

func (api API) Register(mux *http.ServeMux) {
	api.registerViews(mux)
	mux.HandleFunc("POST "+path, api.submit)
	mux.HandleFunc("POST "+path+"/{appeal}/uphold", api.decide(appeals.Upheld))
	mux.HandleFunc("POST "+path+"/{appeal}/reject", api.decide(appeals.Rejected))
}

func (api API) submit(w http.ResponseWriter, r *http.Request) {
	var input appeals.Submission
	if !readBody(w, r, &input) {
		return
	}
	input.TournamentID = r.PathValue("tournament")
	if !appeals.ValidID(input.TeamParticipationID) {
		fail(w, appeals.ErrInvalid)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	actor, ok := api.authorize(ctx, w, r, "appeal:create", input.Scope)
	if !ok {
		return
	}
	value, replay, err := api.Intake.Submit(ctx, input, actor, r.Header.Get("Idempotency-Key"), api.Now())
	if err != nil {
		fail(w, err)
		return
	}
	status := http.StatusCreated
	if replay {
		status = http.StatusOK
	}
	send(w, status, value)
}

func (api API) decide(status appeals.Status) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scope := appeals.Scope{TournamentID: r.PathValue("tournament")}
		id := r.PathValue("appeal")
		if !appeals.ValidID(id) {
			fail(w, appeals.ErrInvalid)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		actor, ok := api.authorize(ctx, w, r, "appeal:decide", scope)
		if !ok {
			return
		}
		var body struct {
			Reason  string           `json:"reason"`
			Changes []appeals.Change `json:"changes"`
		}
		if !readBody(w, r, &body) {
			return
		}
		if status == appeals.Upheld && api.ChangeTasks != nil {
			target, err := api.Targets.DecisionTarget(ctx, scope.TournamentID, id)
			if err == nil && target.Status != appeals.Submitted {
				err = appeals.ErrDecided
			}
			if err == nil {
				err = api.ChangeTasks.VerifyChangeTasks(ctx, target.Scope, target.ContestedVersionID, body.Changes)
			}
			if err != nil {
				fail(w, err)
				return
			}
		}
		result, err := api.Decisions.Decide(ctx, scope.TournamentID, id, appeals.DecisionInput{
			Status: status, ActorID: actor, Reason: body.Reason, Changes: body.Changes, Now: api.Now(),
		})
		if err != nil {
			fail(w, err)
			return
		}
		send(w, http.StatusOK, result)
	}
}

func (api API) authorize(ctx context.Context, w http.ResponseWriter, r *http.Request, action string, scope appeals.Scope) (string, bool) {
	if !appeals.ValidID(scope.TournamentID) {
		fail(w, appeals.ErrInvalid)
		return "", false
	}
	if api.Gate != nil {
		actor, err := api.Gate.Authorize(ctx, r.Header.Get("Authorization"), action, scope)
		if err == nil && appeals.ValidID(actor) {
			return actor, true
		}
		if errors.Is(err, ErrUnauthenticated) {
			w.Header().Set("WWW-Authenticate", "Bearer")
		}
		fail(w, err)
		return "", false
	}
	send(w, http.StatusServiceUnavailable, map[string]string{"code": "unavailable"})
	return "", false
}

func readBody(w http.ResponseWriter, r *http.Request, target any) bool {
	err := servicehttp.DecodeJSON(w, r, target, 256<<10)
	if err == nil {
		return true
	}
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		send(w, http.StatusRequestEntityTooLarge, map[string]string{"code": "body_too_large"})
	} else {
		fail(w, appeals.ErrInvalid)
	}
	return false
}

func fail(w http.ResponseWriter, err error) {
	status, code := http.StatusServiceUnavailable, "unavailable"
	switch {
	case errors.Is(err, appeals.ErrCorrectionTooLarge):
		status, code = http.StatusRequestEntityTooLarge, "body_too_large"
	case errors.Is(err, appeals.ErrInvalid):
		status, code = 400, "invalid_request"
	case errors.Is(err, ErrUnauthenticated):
		status, code = 401, "unauthorized"
	case errors.Is(err, ErrForbidden):
		status, code = 403, "forbidden"
	case errors.Is(err, appeals.ErrNotFound):
		status, code = 404, "not_found"
	case errors.Is(err, appeals.ErrWindowClosed):
		status, code = 409, "appeal_window_closed"
	case errors.Is(err, appeals.ErrDuplicate):
		status, code = 409, "appeal_already_exists"
	case errors.Is(err, appeals.ErrIdempotency):
		status, code = 409, "idempotency_conflict"
	case errors.Is(err, appeals.ErrDecided):
		status, code = 409, "appeal_already_decided"
	}
	send(w, status, map[string]string{"code": code})
}

func send(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
