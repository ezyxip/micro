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
	// The rules fixture uses this ID. Each make integration-test run uses its own database.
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
	sheetURL, version := s.sheet("team", "allowed")
	s.checkTLSBoundaries(version)
	s.json(http.MethodPost, submit, s.leader, "missing", appeal, 404)
	s.json(http.MethodPost, submit, s.leader, "foreign-version",
		`{"teamParticipationId":"other","contestedCheckVersionId":"`+version+`"}`, 404)
	opened := parse[struct{ AppealID string }](t, s.json(http.MethodPost, submit, s.leader, "allowed",
		`{"teamParticipationId":"team","contestedCheckVersionId":"`+version+`"}`, 201))
	s.role(http.MethodPut, "commission", "appeal_commission_member")
	s.json(http.MethodPost, submit+"/"+opened.AppealID+"/uphold", s.commission, "", `{"changes":[{"taskCode":"typo","verdict":"correct"}]}`, 400)
	t.Run("access unavailable", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		check := *s
		check.t = t
		// Pause exercises the authorization deadline while keeping the dynamic ports
		// assigned by Compose for later requests and TestContainerWorkflow.
		if output, err := s.compose(ctx, "pause", "access"); err != nil {
			t.Fatalf("pause access: %v: %s", err, output)
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if output, err := s.compose(ctx, "unpause", "access"); err != nil {
				t.Errorf("unpause access: %v: %s", err, output)
			}
		})
		check.json(http.MethodPost, intake, s.operator, "unavailable", strings.Replace(sheet, `"q"`, `"unused"`, 1), 503)
		check.json(http.MethodPost, submit, s.leader, "unavailable", appeal, 503)
		check.json(http.MethodGet, sheetURL+"/checks", s.operator, "", "", 503)
	})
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

func (s *stack) checkTLSBoundaries(version string) {
	s.t.Helper()
	authorize := mustEnv(s.t, "TEST_ACCESS_INTERNAL_URL") + "/internal/v1/authorize"
	bootstrap := mustEnv(s.t, "TEST_ACCESS_INTERNAL_URL") + "/internal/v1/tournaments/" + s.tournament + "/administrators/admin"
	body := []byte(`{"subject":"operator","action":"scan:upload","tournamentId":"` + s.tournament + `","resource":{"kind":"tournament"}}`)
	s.request(s.internal("answers"), requestSpec{method: http.MethodPost, url: authorize, body: body}, 200)
	s.request(s.internal("access-bootstrap"), requestSpec{method: http.MethodPost, url: authorize, body: body}, 403)
	s.request(s.internal("appeals"), requestSpec{method: http.MethodPut, url: bootstrap}, 403)
	answer := mustEnv(s.t, "TEST_ANSWERS_INTERNAL_URL") + "/internal/v1/tournaments/" + s.tournament + "/team-participations/team/check-versions/" + version
	s.request(s.internal("answers"), requestSpec{method: http.MethodGet, url: answer}, 403)
	client := s.internal("answers")
	client.Transport.(*http.Transport).TLSClientConfig.Certificates = nil
	if response, err := client.Get(authorize); err == nil {
		if err := response.Body.Close(); err != nil {
			s.t.Error(err)
		}
		s.t.Fatal("access listener accepted client without certificate")
	}
}
