// Package httpapi provides the HTTP transport of the answers service.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/ezyxip/micro/internal/answers"
	"github.com/ezyxip/micro/internal/checkref"
	"github.com/ezyxip/micro/internal/servicehttp"
)

var (
	ErrUnauthenticated = errors.New("unauthenticated")
	ErrForbidden       = errors.New("forbidden")
	ErrUnavailable     = errors.New("authorization unavailable")
)

type Gate interface {
	Authorize(context.Context, string, string, answers.GameScope) (actorID string, err error)
}

type SheetReader interface {
	Sheet(context.Context, answers.GameScope, string) (answers.AnswerSheet, error)
}

type VersionReader interface {
	CheckReference(context.Context, string, string, string) (checkref.Response, error)
}

type AppealCorrector interface {
	ApplyAppeal(context.Context, string, answers.AppealCorrection, time.Time) (string, error)
}

type API struct {
	Corrections AppealCorrector
	Sheets      SheetReader
	Versions    VersionReader
	Ready       http.HandlerFunc
	Intake      answers.Intake
	Reviews     Reviews
	Attachments Attachments
	ScanObjects ScanObjects
	Gate        Gate
	Now         func() time.Time
}

func (api API) RegisterPublic(mux *http.ServeMux) {
	mux.HandleFunc("POST "+gamePath+"/answer-sheets", api.accept)
	api.registerReview(mux)
	api.registerScans(mux)
}

func (api API) accept(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		TeamParticipationID string `json:"teamParticipationId"`
		Answers             []struct {
			TaskCode string  `json:"taskCode"`
			Value    *string `json:"value"`
		} `json:"answers"`
	}
	if !decode(w, r, &payload) {
		return
	}
	scope := answers.GameScope{TournamentID: r.PathValue("tournament"), GameID: r.PathValue("game"), TeamParticipationID: payload.TeamParticipationID}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	actor, ok := api.authorize(ctx, w, r, "answer_sheet:create", scope)
	if !ok {
		return
	}
	var missing []answers.FieldError
	entries := make([]answers.Answer, 0, len(payload.Answers))
	for i, entry := range payload.Answers {
		if entry.Value == nil {
			missing = append(missing, answers.FieldError{Field: fmt.Sprintf("answers[%d].value", i), Code: "required"})
			entries = append(entries, answers.Answer{TaskCode: entry.TaskCode})
			continue
		}
		entries = append(entries, answers.Answer{TaskCode: entry.TaskCode, Value: *entry.Value})
	}
	input := answers.IntakeInput{GameScope: scope, Answers: entries}
	key := r.Header.Get("Idempotency-Key")
	if len(missing) > 0 {
		fail(w, &answers.ValidationError{Fields: append(answers.IntakeErrors(input, actor, key), missing...)})
		return
	}
	result, err := api.Intake.Submit(ctx, input, actor, key, api.Now())
	if err != nil {
		fail(w, err)
		return
	}
	status := http.StatusCreated
	if result.Replay {
		status = http.StatusOK
	}
	writeJSON(w, status, result.Sheet)
}

func (api API) authorize(ctx context.Context, w http.ResponseWriter, r *http.Request, action string, scope answers.GameScope) (string, bool) {
	if api.Gate == nil {
		problem(w, http.StatusServiceUnavailable, "unavailable")
		return "", false
	}
	actor, err := api.Gate.Authorize(ctx, r.Header.Get("Authorization"), action, scope)
	switch {
	case err == nil && actor != "":
		return actor, true
	case errors.Is(err, ErrUnauthenticated):
		w.Header().Set("WWW-Authenticate", "Bearer")
		problem(w, http.StatusUnauthorized, "unauthorized")
	case errors.Is(err, ErrForbidden):
		problem(w, http.StatusForbidden, "forbidden")
	default:
		problem(w, http.StatusServiceUnavailable, "unavailable")
	}
	return "", false
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	err := servicehttp.DecodeJSON(w, r, dst, 256<<10)
	if err == nil {
		return true
	}
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		problem(w, http.StatusRequestEntityTooLarge, "body_too_large")
	} else {
		problem(w, http.StatusBadRequest, "invalid_request")
	}
	return false
}

func fail(w http.ResponseWriter, err error) {
	if invalid, ok := errors.AsType[*answers.ValidationError](err); ok {
		writeJSON(w, http.StatusUnprocessableEntity, struct {
			Code   string               `json:"code"`
			Fields []answers.FieldError `json:"fields"`
		}{"validation_failed", invalid.Fields})
		return
	}
	switch {
	case errors.Is(err, answers.ErrNotFound):
		problem(w, http.StatusNotFound, "not_found")
	case errors.Is(err, answers.ErrRevisionConflict):
		problem(w, http.StatusConflict, "revision_conflict")
	case errors.Is(err, checkref.ErrTooLarge):
		problem(w, http.StatusUnprocessableEntity, "check_reference_too_large")
	case errors.Is(err, answers.ErrIntakeClosed):
		problem(w, http.StatusConflict, "intake_closed")
	case errors.Is(err, answers.ErrTeamNotAdmitted):
		problem(w, http.StatusForbidden, "team_not_admitted")
	case errors.Is(err, answers.ErrIdempotencyConflict):
		problem(w, http.StatusConflict, "idempotency_conflict")
	case errors.Is(err, answers.ErrTaskAlreadySubmitted):
		problem(w, http.StatusConflict, "task_already_submitted")
	default:
		problem(w, http.StatusServiceUnavailable, "unavailable")
	}
}

func problem(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"code": code})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
