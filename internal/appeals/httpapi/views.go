package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/ezyxip/micro/internal/appeals"
)

type Views interface {
	List(context.Context, appeals.Scope, appeals.Status, string) ([]appeals.Appeal, error)
	View(context.Context, appeals.Scope, string) (appeals.View, error)
}

func (api API) registerViews(mux *http.ServeMux) {
	mux.HandleFunc("GET "+path+"/mine", api.list(true))
	mux.HandleFunc("GET "+path+"/queue", api.list(false))
	mux.HandleFunc("GET "+path+"/{appeal}", api.view)
}

func (api API) list(mine bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scope := appeals.Scope{TournamentID: r.PathValue("tournament")}
		if mine {
			scope.TeamParticipationID = r.URL.Query().Get("teamParticipationId")
			if !appeals.ValidID(scope.TeamParticipationID) {
				fail(w, appeals.ErrInvalid)
				return
			}
		}
		status := appeals.Status(r.URL.Query().Get("status"))
		after := r.URL.Query().Get("after")
		if (status != "" && status != appeals.Submitted && status != appeals.Upheld && status != appeals.Rejected) ||
			(after != "" && !appeals.ValidID(after)) {
			fail(w, appeals.ErrInvalid)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if _, ok := api.authorize(ctx, w, r, "appeal:read", scope); !ok {
			return
		}
		items, err := api.Views.List(ctx, scope, status, after)
		if err != nil {
			fail(w, err)
			return
		}
		send(w, http.StatusOK, struct {
			Items []appeals.Appeal `json:"items"`
		}{items})
	}
}

func (api API) view(w http.ResponseWriter, r *http.Request) {
	scope := appeals.Scope{TournamentID: r.PathValue("tournament"), TeamParticipationID: r.URL.Query().Get("teamParticipationId")}
	id := r.PathValue("appeal")
	if !appeals.ValidID(id) || (scope.TeamParticipationID != "" && !appeals.ValidID(scope.TeamParticipationID)) {
		fail(w, appeals.ErrInvalid)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if _, ok := api.authorize(ctx, w, r, "appeal:read", scope); !ok {
		return
	}
	view, err := api.Views.View(ctx, scope, id)
	if err != nil {
		fail(w, err)
		return
	}
	send(w, http.StatusOK, view)
}
