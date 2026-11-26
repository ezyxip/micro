package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/ezyxip/micro/internal/answers"
)

type Reviews interface {
	Queue(context.Context, string, string, string) ([]answers.QueueItem, error)
	Sheet(context.Context, answers.GameScope, string) (answers.AnswerSheet, error)
	History(context.Context, answers.GameScope, string, int64) ([]answers.CheckVersion, error)
	Record(context.Context, answers.CheckCommand) (answers.CheckVersion, error)
	Correct(context.Context, answers.CheckCommand) (answers.CheckVersion, error)
	ApplyAppeal(context.Context, string, answers.AppealCorrection, time.Time) (string, error)
	CheckReference(context.Context, string, string, string) (answers.CheckRef, error)
}

const gamePath = "/v1/tournaments/{tournament}/games/{game}"
const sheetPath = gamePath + "/team-participations/{team}/answer-sheets/{sheet}"

func (api API) registerReview(mux *http.ServeMux) {
	mux.HandleFunc("GET "+gamePath+"/review-queue", api.queue)
	mux.HandleFunc("GET "+sheetPath, api.sheet)
	mux.HandleFunc("GET "+sheetPath+"/checks", api.history)
	mux.HandleFunc("POST "+sheetPath+"/checks", api.writeCheck("check:create", api.Reviews.Record))
	mux.HandleFunc("POST "+sheetPath+"/check-corrections", api.writeCheck("check:correct", api.Reviews.Correct))
}

func requestScope(r *http.Request) answers.GameScope {
	return answers.GameScope{TournamentID: r.PathValue("tournament"), GameID: r.PathValue("game"), TeamParticipationID: r.PathValue("team")}
}

func (api API) queue(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	scope := requestScope(r)
	after := r.URL.Query().Get("after")
	if !answers.ValidID(scope.TournamentID) || !answers.ValidID(scope.GameID) || (after != "" && !answers.ValidID(after)) {
		problem(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if _, ok := api.authorize(ctx, w, r, "check:create", scope); !ok {
		return
	}
	items, err := api.Reviews.Queue(ctx, scope.TournamentID, scope.GameID, after)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Items []answers.QueueItem `json:"items"`
	}{items})
}

func (api API) sheet(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	scope := requestScope(r)
	if _, ok := api.reviewActor(ctx, w, r, "answer_sheet:read", scope); !ok {
		return
	}
	sheet, err := api.Reviews.Sheet(ctx, scope, r.PathValue("sheet"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sheet)
}

func (api API) history(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	scope := requestScope(r)
	if _, ok := api.reviewActor(ctx, w, r, "check:read", scope); !ok {
		return
	}
	var before int64
	if cursor := r.URL.Query().Get("beforeRevision"); cursor != "" {
		var err error
		before, err = strconv.ParseInt(cursor, 10, 64)
		if err != nil || before <= 0 {
			problem(w, http.StatusBadRequest, "invalid_request")
			return
		}
	}
	versions, err := api.Reviews.History(ctx, scope, r.PathValue("sheet"), before)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Versions []answers.CheckVersion `json:"versions"`
	}{versions})
}

func (api API) writeCheck(action string, save func(context.Context, answers.CheckCommand) (answers.CheckVersion, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		scope := requestScope(r)
		actor, ok := api.reviewActor(ctx, w, r, action, scope)
		if !ok {
			return
		}
		var body answers.CheckChange
		if !decode(w, r, &body) {
			return
		}
		version, err := save(ctx, answers.CheckCommand{
			GameScope: scope, SheetID: r.PathValue("sheet"), CheckChange: body, ActorID: actor, Now: api.Now(),
		})
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, version)
	}
}

func (api API) reviewActor(ctx context.Context, w http.ResponseWriter, r *http.Request, action string, scope answers.GameScope) (string, bool) {
	if !answers.ValidID(scope.TournamentID) || !answers.ValidID(scope.GameID) ||
		!answers.ValidID(scope.TeamParticipationID) || !answers.ValidID(r.PathValue("sheet")) {
		problem(w, http.StatusBadRequest, "invalid_request")
		return "", false
	}
	return api.authorize(ctx, w, r, action, scope)
}
