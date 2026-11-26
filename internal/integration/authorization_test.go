//go:build integration

package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAuthorizationContainers(t *testing.T) {
	s := newStack(t, "authorization")
	const foreign = "authorization-foreign"
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := s.db["access"].Exec(ctx, "DELETE FROM app.technical_audit WHERE tournament_id=$1", foreign); err != nil {
			t.Error(err)
		}
	})
	intake := s.answers + s.path() + "/games/game/answer-sheets"
	submit := s.appeals + s.path() + "/appeals"
	sheet := `{"teamParticipationId":"team","answers":[{"taskCode":"q","value":"x"}]}`
	appeal := `{"teamParticipationId":"team","contestedCheckVersionId":"missing"}`
	s.json(http.MethodPost, intake, s.outsider, "denied", sheet, 403)
	s.json(http.MethodPost, submit, s.outsider, "denied", appeal, 403)
	s.role(http.MethodPut, "operator", "intake_operator")
	s.role(http.MethodPut, "operator", "judge")
	s.leaderFor("team")
	s.leaderFor("other")
	s.json(http.MethodPost, strings.Replace(intake, s.path(), "/v1/tournaments/"+foreign, 1), s.operator, "foreign", sheet, 403)
	s.json(http.MethodPost, strings.Replace(submit, s.path(), "/v1/tournaments/"+foreign, 1), s.leader, "foreign", appeal, 403)
	_, version := s.sheet("team", "allowed")
	s.json(http.MethodPost, submit, s.leader, "missing", appeal, 404)
	s.json(http.MethodPost, submit, s.leader, "foreign-version",
		`{"teamParticipationId":"other","contestedCheckVersionId":"`+version+`"}`, 404)
	opened := parse[struct{ AppealID string }](t, s.json(http.MethodPost, submit, s.leader, "allowed",
		`{"teamParticipationId":"team","contestedCheckVersionId":"`+version+`"}`, 201))
	s.role(http.MethodPut, "commission", "appeal_commission_member")
	s.role(http.MethodDelete, "commission", "appeal_commission_member")
	s.json(http.MethodPost, submit+"/"+opened.AppealID+"/reject", s.commission, "", `{"reason":"revoked"}`, 403)
	s.role(http.MethodDelete, "operator", "intake_operator")
	s.json(http.MethodPost, intake, s.operator, "revoked", sheet, 403)
	s.json(http.MethodDelete, s.access+s.path()+"/team-participations/team/leader/leader", s.admin, "", "", 204)
	s.json(http.MethodPost, submit, s.leader, "revoked", appeal, 403)
	for _, check := range []struct {
		db, query string
		want      int
	}{
		{"answers", "SELECT count(*) FROM app.answer_sheets WHERE tournament_id=$1 OR tournament_id=$2", 1},
		{"appeals", "SELECT count(*) FROM app.appeals WHERE tournament_id=$1 OR tournament_id=$2", 1},
		{"appeals", "SELECT count(*) FROM app.appeal_decisions d JOIN app.appeals a ON a.id=d.appeal_id WHERE a.tournament_id IN ($1,$2)", 0},
	} {
		var count int
		if err := s.db[check.db].QueryRow(t.Context(), check.query, s.tournament, foreign).Scan(&count); err != nil || count != check.want {
			t.Fatalf("%s side effects: count=%d want=%d err=%v", check.db, count, check.want, err)
		}
	}
}
