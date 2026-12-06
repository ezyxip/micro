//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ezyxip/micro/internal/servicehttp"
)

type stack struct {
	t                                             *testing.T
	root, tournament                              string
	public                                        *http.Client
	access, answers, appeals                      string
	admin, operator, leader, commission, outsider string
	db                                            map[string]*pgxpool.Pool
}

func mustEnv(t *testing.T, name string) string {
	t.Helper()
	v := os.Getenv(name)
	if v == "" {
		t.Fatalf("%s required. Run make integration-test", name)
	}
	return v
}

func newStack(t *testing.T, tournament string) *stack {
	t.Helper()
	s := &stack{t: t, root: mustEnv(t, "TEST_RUNTIME_DIR"), tournament: tournament,
		access: mustEnv(t, "TEST_ACCESS_URL"), answers: mustEnv(t, "TEST_ANSWERS_URL"), appeals: mustEnv(t, "TEST_APPEALS_URL"),
		public: &http.Client{Timeout: 8 * time.Second}, db: make(map[string]*pgxpool.Pool)}
	key, err := os.ReadFile(filepath.Join(s.root, "jwt.pem"))
	if err != nil {
		t.Fatal(err)
	}
	rsa, err := jwt.ParseRSAPrivateKeyFromPEM(key)
	if err != nil {
		t.Fatal(err)
	}
	for id, token := range map[string]*string{"admin": &s.admin, "operator": &s.operator, "leader": &s.leader, "commission": &s.commission, "outsider": &s.outsider} {
		claims := jwt.RegisteredClaims{Issuer: "https://test.micro.invalid", Audience: jwt.ClaimStrings{"access-test"}, Subject: id,
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))}
		value := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		value.Header["typ"], value.Header["kid"] = "at+jwt", "integration"
		*token, err = value.SignedString(rsa)
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"access", "answers", "appeals"} {
		db, err := pgxpool.New(t.Context(), mustEnv(t, "TEST_"+strings.ToUpper(name)+"_DSN"))
		if err != nil {
			t.Fatal("invalid test database configuration")
		}
		s.db[name] = db
		t.Cleanup(db.Close)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for _, entry := range []struct{ db, query string }{
			{"access", "DELETE FROM app.technical_audit WHERE tournament_id=$1"},
			{"access", "DELETE FROM app.access_tournament WHERE id=$1"},
			{"appeals", "DELETE FROM app.appeals WHERE tournament_id=$1"},
			{"answers", "DELETE FROM app.answer_sheet_attachments WHERE answer_sheet_id IN (SELECT id FROM app.answer_sheets WHERE tournament_id=$1)"},
			{"answers", "DELETE FROM app.answer_sheets WHERE tournament_id=$1"},
		} {
			if _, err := s.db[entry.db].Exec(ctx, entry.query, tournament); err != nil {
				t.Error(err)
			}
		}
	})
	bootstrap := s.internal("access-bootstrap")
	url := mustEnv(t, "TEST_ACCESS_INTERNAL_URL") + "/internal/v1/tournaments/" + tournament + "/administrators/admin"
	s.request(bootstrap, requestSpec{method: http.MethodPut, url: url}, http.StatusNoContent)
	return s
}

func (s *stack) internal(service string) *http.Client {
	s.t.Helper()
	dir := filepath.Join(s.root, service)
	client, err := servicehttp.TLSClient(filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem"), filepath.Join(dir, "ca.pem"))
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(client.CloseIdleConnections)
	return client
}

type requestSpec struct {
	method, url, token, key, contentType string
	body                                 []byte
}

func (s *stack) request(client *http.Client, spec requestSpec, want int) []byte {
	s.t.Helper()
	method, url, token, key, contentType, body := spec.method, spec.url, spec.token, spec.key, spec.contentType, spec.body
	req, err := http.NewRequestWithContext(s.t.Context(), method, url, bytes.NewReader(body))
	if err != nil {
		s.t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := client.Do(req)
	if err != nil {
		s.t.Fatalf("%s %s: %v", method, url, err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			s.t.Error(err)
		}
	}()
	result, err := io.ReadAll(io.LimitReader(resp.Body, 22<<20))
	if err != nil {
		s.t.Fatal(err)
	}
	if resp.StatusCode != want {
		s.t.Fatalf("%s %s: got %d want %d: %s", method, url, resp.StatusCode, want, result)
	}
	return result
}

func (s *stack) json(method, url, token, key, body string, want int) []byte {
	s.t.Helper()
	return s.request(s.public, requestSpec{method: method, url: url, token: token, key: key, contentType: "application/json", body: []byte(body)}, want)
}

func parse[T any](t *testing.T, data []byte) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func (s *stack) role(method, user, role string) {
	s.t.Helper()
	s.json(method, s.access+s.path()+"/committee/"+user+"/roles/"+role, s.admin, "", "", 204)
}

func (s *stack) path() string { return "/v1/tournaments/" + s.tournament }

func (s *stack) leaderFor(team string) {
	s.t.Helper()
	s.json(http.MethodPut, s.access+s.path()+"/team-participations/"+team+"/leader", s.admin, "", `{"userId":"leader"}`, 204)
}

func (s *stack) sheet(team, key string) (url, version string) {
	s.t.Helper()
	url = s.acceptSheet(team, key)
	return url, s.recordCheck(url)
}

func (s *stack) acceptSheet(team, key string) string {
	s.t.Helper()
	game := s.answers + s.path() + "/games/game"
	body := `{"teamParticipationId":"` + team + `","answers":[{"taskCode":"q","value":"x"}]}`
	sheet := parse[struct{ ID string }](s.t, s.json(http.MethodPost, game+"/answer-sheets", s.operator, key, body, 201))
	if sheet.ID == "" {
		s.t.Fatal("missing sheet id")
	}
	return game + "/team-participations/" + team + "/answer-sheets/" + sheet.ID
}

func (s *stack) recordCheck(url string) string {
	s.t.Helper()
	initial := parse[struct{ CheckVersionID string }](s.t, s.json(http.MethodPost, url+"/checks", s.operator, "",
		`{"findings":[{"taskCode":"q","verdict":"incorrect"}]}`, 201))
	if initial.CheckVersionID == "" {
		s.t.Fatal("missing version id")
	}
	return initial.CheckVersionID
}

func (s *stack) compose(ctx context.Context, args ...string) ([]byte, error) {
	s.t.Helper()
	project := mustEnv(s.t, "TEST_COMPOSE_PROJECT")
	if !strings.HasPrefix(project, "micro-test-") {
		s.t.Fatalf("unexpected test Compose project %q", project)
	}
	cli := exec.CommandContext(ctx, "docker", append([]string{"compose", "-p", project, "-f", "deploy/compose.test.yaml"}, args...)...)
	cli.Dir = filepath.Join("..", "..")
	return cli.CombinedOutput()
}
