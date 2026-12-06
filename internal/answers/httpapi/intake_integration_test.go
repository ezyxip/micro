//go:build integration

package httpapi

import (
	"context"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ezyxip/micro/internal/answers"
)

type testGate struct{ tournament string }

func (gate testGate) Authorize(_ context.Context, header, _ string, scope answers.GameScope) (string, error) {
	if header != "Bearer fixture" {
		return "", ErrUnauthenticated
	}
	if scope.TournamentID != gate.tournament {
		return "", ErrForbidden
	}
	return "operator", nil
}

type testRules struct{}

func (testRules) IntakeOpen(context.Context, answers.GameScope, time.Time) (bool, error) {
	return true, nil
}

func (testRules) TeamAdmitted(context.Context, answers.GameScope) (bool, error) { return true, nil }

func testAPI(t *testing.T) (API, string) {
	t.Helper()
	dsn := os.Getenv("TEST_ANSWERS_DSN")
	if dsn == "" {
		t.Fatal("TEST_ANSWERS_DSN is required")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal("invalid test DB configuration")
	}
	t.Cleanup(pool.Close)
	id := rand.Text()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := pool.Exec(ctx, "DELETE FROM app.answer_sheets WHERE tournament_id=$1", id); err != nil {
			t.Error(err)
		}
	})
	store := answers.NewPostgres(pool)
	return API{Intake: answers.Intake{Store: store, Rules: testRules{}}, Reviews: store, Sheets: store, Versions: store, Corrections: store, Gate: testGate{id}, Now: time.Now}, id
}

func call(t *testing.T, mux *http.ServeMux, method, path, body, token, key string, want int) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	request.Header.Set("Idempotency-Key", key)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != want {
		t.Fatalf("%s %s: got %d, want %d, body %s", method, path, response.Code, want, response.Body)
	}
	return response
}

func TestAnswerIntakeHTTP(t *testing.T) {
	api, id := testAPI(t)
	mux := http.NewServeMux()
	api.RegisterPublic(mux)
	path := "/v1/tournaments/" + id + "/games/game/answer-sheets"
	body := `{"teamParticipationId":"team","answers":[{"taskCode":"q","value":""}]}`
	call(t, mux, http.MethodPost, path, body, "", "key", 401)
	call(t, mux, http.MethodPost, path, `{"teamParticipationId":"team","answers":[{"taskCode":"q"}]}`, "fixture", "key", 422)
	malformed := strings.Replace(body, `"value":""`, "\"value\":\"\xff\"", 1)
	call(t, mux, http.MethodPost, path, malformed, "fixture", "key", 400)
	multiple := call(t, mux, http.MethodPost, path, `{"teamParticipationId":"team","answers":[{"taskCode":"q"},{"taskCode":"q","value":""}]}`, "fixture", "key", 422)
	if !strings.Contains(multiple.Body.String(), "duplicate_task") || !strings.Contains(multiple.Body.String(), "required") {
		t.Fatalf("expected both errors: %s", multiple.Body)
	}
	initial := call(t, mux, http.MethodPost, path, body, "fixture", "key", 201)
	replay := call(t, mux, http.MethodPost, path, body, "fixture", "key", 200)
	if initial.Body.String() != replay.Body.String() {
		t.Fatalf("replay changed response: original=%s replay=%s", initial.Body, replay.Body)
	}
	call(t, mux, http.MethodPost, path, strings.Replace(body, `"value":""`, `"value":"changed"`, 1), "fixture", "key", 409)
}
