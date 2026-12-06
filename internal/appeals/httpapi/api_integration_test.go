//go:build integration

package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ezyxip/micro/internal/appeals"
)

type fixtures struct{}

func (fixtures) Authorize(_ context.Context, bearer, action string, scope appeals.Scope) (string, error) {
	switch {
	case bearer == "Bearer leader" && action == "appeal:create" && scope.TeamParticipationID == "team":
		return "leader", nil
	case bearer == "Bearer commission" && action == "appeal:decide":
		return "commission", nil
	case bearer == "":
		return "", ErrUnauthenticated
	default:
		return "", ErrForbidden
	}
}

func (fixtures) GameForVersion(_ context.Context, _ appeals.Scope, id string) (string, error) {
	if id == "v1" || id == "v2" {
		return "game", nil
	}
	return "", appeals.ErrNotFound
}

func (fixtures) Open(context.Context, string, string, time.Time) (bool, error) { return true, nil }

func TestAppealHTTP(t *testing.T) {
	dsn := os.Getenv("TEST_APPEALS_DSN")
	if dsn == "" {
		t.Fatal("TEST_APPEALS_DSN is required")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal("invalid test DB")
	}
	t.Cleanup(pool.Close)
	id := rand.Text()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := pool.Exec(ctx, "DELETE FROM app.appeals WHERE tournament_id=$1", id); err != nil {
			t.Error(err)
		}
	})
	store := appeals.NewPostgres(pool)
	api := API{Intake: appeals.Intake{Store: store, Versions: fixtures{}, Window: fixtures{}}, Decisions: store, Gate: fixtures{}, Now: time.Now}
	mux := http.NewServeMux()
	api.Register(mux)
	base := "/v1/tournaments/" + id + "/appeals"
	call := func(path, token, key, body string, status int) []byte {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		request.Header.Set("Idempotency-Key", key)
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		if response.Code != status {
			t.Fatalf("%s got %d want %d: %s", path, response.Code, status, response.Body)
		}
		return response.Body.Bytes()
	}
	submit := func(version, key string) appeals.Appeal {
		t.Helper()
		var value appeals.Appeal
		body := `{"teamParticipationId":"team","contestedCheckVersionId":"` + version + `"}`
		if err := json.Unmarshal(call(base, "leader", key, body, 201), &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	call(base, "leader", "key", `{}`, 400)
	call(base, "leader", "key", `{"teamParticipationId":"team","contestedCheckVersionId":"missing","reason":"Please verify"}`, 404)
	a := submit("v1", "key")
	call(base+"/"+a.ID+"/reject", "leader", "", `{"reason":"Outside rules"}`, 403)
	call(base+"/"+a.ID+"/reject", "commission", "", `{"reason":" "}`, 400)
	call(base+"/"+a.ID+"/reject", "commission", "", `{"reason":"Outside rules"}`, 200)
	call(base+"/"+a.ID+"/reject", "commission", "", `{"reason":"Again"}`, 409)
	b := submit("v2", "other")
	body := call(base+"/"+b.ID+"/uphold", "commission", "", `{"changes":[{"taskCode":"Q1","verdict":"correct"}]}`, 200)
	var result appeals.Resolution
	if err := json.Unmarshal(body, &result); err != nil || result.Appeal.Status != appeals.Upheld || result.Decision.ActorID != "commission" {
		t.Fatalf("unexpected resolution %+v, %v", result, err)
	}
}
