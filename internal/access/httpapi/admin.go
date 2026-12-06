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
	userID, role := r.PathValue("user"), access.Role(r.PathValue("role"))
	api.change(w, r, access.AuditRecord{Action: "committee.role.assign", ObjectType: "committee_member", ObjectID: userID, Role: role}, func(v *access.Tournament, actor access.Actor) error {
		return v.AssignRole(actor, userID, role)
	})
}

func (api *API) revokeRole(w http.ResponseWriter, r *http.Request) {
	userID, role := r.PathValue("user"), access.Role(r.PathValue("role"))
	api.change(w, r, access.AuditRecord{Action: "committee.role.revoke", ObjectType: "committee_member", ObjectID: userID, Role: role}, func(v *access.Tournament, actor access.Actor) error {
		return v.RevokeRole(actor, userID, role)
	})
}

func (api *API) removeMember(w http.ResponseWriter, r *http.Request) {
	userID := r.PathValue("user")
	api.change(w, r, access.AuditRecord{Action: "committee.member.remove", ObjectType: "committee_member", ObjectID: userID}, func(v *access.Tournament, actor access.Actor) error {
		return v.RemoveMember(actor, userID)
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
	teamID, userID := r.PathValue("team"), body.UserID
	record := access.AuditRecord{ActorID: actor.UserID, Action: "team.leader.confirm", ObjectType: "team_participation", ObjectID: teamID, TargetUserID: userID, Reason: "administrator"}
	api.update(w, r, record, func(v *access.Tournament) error {
		return v.ConfirmLeader(actor, teamID, userID)
	})
}

func (api *API) revokeLeader(w http.ResponseWriter, r *http.Request) {
	teamID, userID := r.PathValue("team"), r.PathValue("user")
	api.change(w, r, access.AuditRecord{Action: "team.leader.revoke", ObjectType: "team_participation", ObjectID: teamID, TargetUserID: userID}, func(v *access.Tournament, actor access.Actor) error {
		return v.RevokeLeader(actor, teamID, userID)
	})
}

func (api *API) bootstrapAdministrator(w http.ResponseWriter, r *http.Request) {
	if !fromService(r, "access-bootstrap") {
		problem(w, http.StatusForbidden, "forbidden")
		return
	}
	userID := r.PathValue("user")
	record := access.AuditRecord{ActorID: "service:access-bootstrap", Action: "committee.role.assign", ObjectType: "committee_member", ObjectID: userID, Role: access.TournamentAdmin, Reason: "technical_assignment"}
	api.update(w, r, record, func(v *access.Tournament) error {
		return v.AssignRole(access.Actor{TrustedService: true}, userID, access.TournamentAdmin)
	})
}

func (api *API) change(w http.ResponseWriter, r *http.Request, record access.AuditRecord, mutate func(*access.Tournament, access.Actor) error) {
	actor, ok := api.Authenticate(w, r)
	if ok {
		record.ActorID, record.Reason = actor.UserID, "administrator"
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
