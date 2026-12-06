package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/ezyxip/micro/internal/access"
)

func (api *API) audit(w http.ResponseWriter, r *http.Request) {
	actor, ok := api.Authenticate(w, r)
	if !ok {
		return
	}
	scope := access.Scope{TournamentID: r.PathValue("tournament")}
	tournament, ok := api.read(w, r, scope)
	if !ok {
		return
	}
	if !tournament.Authorize(actor.UserID, access.ReadAudit, scope) {
		problem(w, http.StatusForbidden, "forbidden")
		return
	}
	var before int64
	if value := r.URL.Query().Get("beforeId"); value != "" {
		var err error
		before, err = strconv.ParseInt(value, 10, 64)
		if err != nil || before <= 0 {
			problem(w, http.StatusBadRequest, "invalid_request")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	entries, err := api.repository.Audit(ctx, scope.TournamentID, before, 100)
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "unavailable")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Entries []access.AuditEntry `json:"entries"`
	}{entries})
}
