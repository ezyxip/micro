package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/ezyxip/micro/internal/access"
)

func (api *API) RegisterPublic(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/tournaments/{tournament}/committee", api.committee)
	mux.HandleFunc("GET /v1/tournaments/{tournament}/audit", api.audit)
	mux.HandleFunc("GET /v1/tournaments/{tournament}/me", api.self)
	mux.HandleFunc("GET /v1/tournaments/{tournament}/me/actions", api.actions)
	mux.HandleFunc("PUT /v1/tournaments/{tournament}/committee/{user}/roles/{role}", api.assignRole)
	mux.HandleFunc("DELETE /v1/tournaments/{tournament}/committee/{user}/roles/{role}", api.revokeRole)
	mux.HandleFunc("DELETE /v1/tournaments/{tournament}/committee/{user}", api.removeMember)
	mux.HandleFunc("PUT /v1/tournaments/{tournament}/team-participations/{team}/leader", api.confirmLeader)
	mux.HandleFunc("DELETE /v1/tournaments/{tournament}/team-participations/{team}/leader/{user}", api.revokeLeader)
}

func (api *API) assignRole(w http.ResponseWriter, r *http.Request) {
	api.change(w, r, "committee.role.assign", "committee_member", r.PathValue("user"), func(v *access.Tournament, actor access.Actor) error {
		return v.AssignRole(actor, r.PathValue("user"), access.Role(r.PathValue("role")))
	})
}

func (api *API) revokeRole(w http.ResponseWriter, r *http.Request) {
	api.change(w, r, "committee.role.revoke", "committee_member", r.PathValue("user"), func(v *access.Tournament, actor access.Actor) error {
		return v.RevokeRole(actor, r.PathValue("user"), access.Role(r.PathValue("role")))
	})
}

func (api *API) removeMember(w http.ResponseWriter, r *http.Request) {
	api.change(w, r, "committee.member.remove", "committee_member", r.PathValue("user"), func(v *access.Tournament, actor access.Actor) error {
		return v.RemoveMember(actor, r.PathValue("user"))
	})
}

func (api *API) confirmLeader(w http.ResponseWriter, r *http.Request) {
	actor, ok := api.Authenticate(w, r)
	if !ok {
		return
	}
	var body struct {
		UserID string `json:"userId"`
	}
	if !decode(w, r, &body) {
		return
	}
	record := adminRecord(actor.UserID, "team.leader.confirm", "team_participation", r.PathValue("team"), "administrator")
	record.TargetUserID = body.UserID
	api.update(w, r, record, func(v *access.Tournament) error {
		return v.ConfirmLeader(actor, r.PathValue("team"), body.UserID)
	})
}

func (api *API) revokeLeader(w http.ResponseWriter, r *http.Request) {
	api.change(w, r, "team.leader.revoke", "team_participation", r.PathValue("team"), func(v *access.Tournament, actor access.Actor) error {
		return v.RevokeLeader(actor, r.PathValue("team"), r.PathValue("user"))
	})
}

func (api *API) bootstrapAdministrator(w http.ResponseWriter, r *http.Request) {
	if !fromService(r, "access-bootstrap") {
		problem(w, http.StatusForbidden, "forbidden")
		return
	}
	record := adminRecord("service:access-bootstrap", "committee.role.assign", "committee_member", r.PathValue("user"), "technical_assignment")
	record.Role = access.TournamentAdmin
	api.update(w, r, record, func(v *access.Tournament) error {
		return v.AssignRole(access.Actor{TrustedService: true}, r.PathValue("user"), access.TournamentAdmin)
	})
}

func (api *API) change(w http.ResponseWriter, r *http.Request, action, objectType, objectID string, mutate func(*access.Tournament, access.Actor) error) {
	actor, ok := api.Authenticate(w, r)
	if ok {
		record := adminRecord(actor.UserID, action, objectType, objectID, "administrator")
		record.Role = access.Role(r.PathValue("role"))
		if objectType == "team_participation" {
			record.TargetUserID = r.PathValue("user")
		}
		api.update(w, r, record, func(v *access.Tournament) error { return mutate(v, actor) })
	}
}

func (api *API) update(w http.ResponseWriter, r *http.Request, record access.AuditRecord, mutate func(*access.Tournament) error) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	err := api.repository.UpdateAudited(ctx, r.PathValue("tournament"), record, mutate)
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, access.ErrInvalidInput):
		problem(w, http.StatusBadRequest, "invalid_request")
	case errors.Is(err, access.ErrForbidden):
		problem(w, http.StatusForbidden, "forbidden")
	case errors.Is(err, access.ErrLastAdministrator):
		problem(w, http.StatusConflict, "last_administrator")
	default:
		problem(w, http.StatusServiceUnavailable, "unavailable")
	}
}

func adminRecord(actor, action, objectType, objectID, reason string) access.AuditRecord {
	return access.AuditRecord{
		ActorID: actor, Action: action, ObjectType: objectType, ObjectID: objectID, Reason: reason,
	}
}
