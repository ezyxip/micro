//go:build integration

package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ezyxip/micro/internal/access"
)

func database(t *testing.T) (*access.Postgres, string) {
	t.Helper()
	dsn := os.Getenv("TEST_ACCESS_DSN")
	if dsn == "" {
		t.Fatal("TEST_ACCESS_DSN is required")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal("invalid test database configuration")
	}
	t.Cleanup(pool.Close)
	id := "http-" + t.Name() + "-" + rand.Text()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := pool.Exec(ctx, "DELETE FROM app.technical_audit WHERE tournament_id IN ($1, $2)", id, id+"-other"); err != nil {
			t.Error(err)
		}
		if _, err := pool.Exec(ctx, "DELETE FROM app.technical_audit WHERE tournament_id=$1", id); err != nil {
			t.Error(err)
		}
		if _, err := pool.Exec(ctx, "DELETE FROM app.access_tournament WHERE id=$1", id); err != nil {
			t.Error(err)
		}
	})
	return access.NewPostgres(pool), id
}

func request(handler http.Handler, method, path, body, bearer, service string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if service != "" {
		// Model the verified peer after the separate listener's TLS handshake.
		req.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{{DNSNames: []string{service}}}}}
	}
	result := httptest.NewRecorder()
	handler.ServeHTTP(result, req)
	return result
}

func TestAuthorizeReadsCurrentPermissions(t *testing.T) {
	repository, tournamentID := database(t)
	admin := access.Actor{UserID: "admin"}
	if err := repository.Update(t.Context(), tournamentID, func(v *access.Tournament) error {
		if err := v.AssignRole(access.Actor{TrustedService: true}, "admin", access.TournamentAdmin); err != nil {
			return err
		}
		if err := v.AssignRole(admin, "operator", access.IntakeOperator); err != nil {
			return err
		}
		return v.ConfirmLeader(admin, "team", "leader")
	}); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	New(repository, nil).RegisterInternal(mux)
	check := func(subject, action, id, participation, service string, wantStatus int, allowed bool) {
		t.Helper()
		kind := "tournament"
		if participation != "" {
			kind = "team_participation"
		}
		body, err := json.Marshal(map[string]any{"subject": subject, "action": action, "tournamentId": id,
			"resource": map[string]string{"kind": kind, "teamParticipationId": participation}})
		if err != nil {
			t.Fatal(err)
		}
		response := request(mux, http.MethodPost, "/internal/v1/authorize", string(body), "", service)
		if response.Code != wantStatus {
			t.Fatalf("status=%d want=%d body=%s", response.Code, wantStatus, response.Body)
		}
		if wantStatus == http.StatusOK {
			var reply struct{ Allowed *bool }
			if err := json.Unmarshal(response.Body.Bytes(), &reply); err != nil || reply.Allowed == nil || *reply.Allowed != allowed {
				t.Fatalf("allowed=%t expected, reply %s", allowed, response.Body)
			}
		}
	}
	check("operator", "scan:upload", tournamentID, "", "", http.StatusForbidden, false)
	check("operator", "scan:upload", tournamentID, "", "answers", http.StatusOK, true)
	check("operator", "scan:upload", tournamentID+"-other", "", "answers", http.StatusOK, false)
	check("leader", "scan:read", tournamentID, "team", "answers", http.StatusOK, true)
	check("leader", "scan:read", tournamentID, "other", "answers", http.StatusOK, false)
	if err := repository.Update(t.Context(), tournamentID, func(v *access.Tournament) error {
		return v.RevokeRole(admin, "operator", access.IntakeOperator)
	}); err != nil {
		t.Fatal(err)
	}
	check("operator", "scan:upload", tournamentID, "", "answers", http.StatusOK, false)
}
