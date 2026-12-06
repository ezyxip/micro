//go:build integration

package appeals

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestWorkerDelivery(t *testing.T) {
	dsn := os.Getenv("TEST_APPEALS_DSN")
	if dsn == "" {
		t.Fatal("TEST_APPEALS_DSN is required")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal("invalid test database settings")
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
	repository := NewPostgres(pool)
	deps := testDependencies{exists: true, open: true}
	intake := Intake{Store: repository, Versions: deps, Window: deps}
	submit := func(version string, status Status) Appeal {
		t.Helper()
		a, _, err := intake.Submit(t.Context(), Submission{Scope: Scope{TournamentID: id, TeamParticipationID: "team"}, ContestedVersionID: version}, "leader", version, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		cmd := DecisionInput{Status: status, ActorID: "judge", Now: time.Now(), Reason: "reason"}
		if status == Upheld {
			cmd.Changes = []Change{{TaskCode: "q", Verdict: Patch[string]{Set: true, Value: "correct"}}}
		}
		if _, err := repository.Decide(t.Context(), id, a.ID, cmd); err != nil {
			t.Fatal(err)
		}
		return a
	}

	rejected := submit("rejected", Rejected)
	var requests atomic.Int32
	accepted := submit("accepted", Upheld)
	stub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ ContestedCheckVersionID string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Method != http.MethodPut ||
			r.URL.Path != "/internal/v1/appeal-corrections/"+accepted.ID || body.ContestedCheckVersionID != "accepted" {
			t.Error("unexpected correction request")
			w.WriteHeader(400)
			return
		}
		if requests.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		if err := json.NewEncoder(w).Encode(map[string]string{"appealId": accepted.ID, "checkVersionId": "v2"}); err != nil {
			t.Error(err)
		}
	}))
	defer stub.Close()
	worker, err := NewWorker(repository, stub.Client(), stub.URL)
	if err != nil {
		t.Fatal(err)
	}
	step := func() {
		t.Helper()
		if worked, err := worker.step(t.Context()); !worked || err != nil {
			t.Fatalf("expected delivery, worked=%t err=%v", worked, err)
		}
	}
	step()
	var status string
	if err := pool.QueryRow(t.Context(), "SELECT status FROM app.correction_outbox WHERE appeal_id=$1", accepted.ID).Scan(&status); err != nil || status != "pending" {
		t.Fatalf("temporary failure status=%s err=%v", status, err)
	}
	if _, err := pool.Exec(t.Context(), "UPDATE app.correction_outbox SET available_at=clock_timestamp() WHERE appeal_id=$1", accepted.ID); err != nil {
		t.Fatal(err)
	}
	step()
	if err := pool.QueryRow(t.Context(), "SELECT status FROM app.correction_outbox WHERE appeal_id=$1", accepted.ID).Scan(&status); err != nil || status != "delivered" || requests.Load() != 2 {
		t.Fatalf("delivery status=%s count=%d err=%v", status, requests.Load(), err)
	}
	var count int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM app.correction_outbox WHERE appeal_id=$1", rejected.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("rejection queued delivery count=%d err=%v", count, err)
	}

	cancelled := submit("cancelled", Upheld)
	started := make(chan struct{})
	blocked := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
		}
		close(started)
		<-r.Context().Done()
	}))
	defer blocked.Close()
	slow, err := NewWorker(repository, blocked.Client(), blocked.URL)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	finished := make(chan error, 1)
	go func() { finished <- slow.Run(ctx) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("worker did not start delivery")
	}
	cancel()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("worker did not stop on cancellation")
	}

	var previous string
	if err := pool.QueryRow(t.Context(), "SELECT lease_owner FROM app.correction_outbox WHERE appeal_id=$1", cancelled.ID).Scan(&previous); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), "UPDATE app.correction_outbox SET leased_until=clock_timestamp() WHERE appeal_id=$1", cancelled.ID); err != nil {
		t.Fatal(err)
	}
	next, err := repository.claimDelivery(t.Context())
	if err != nil || next.id != cancelled.ID || next.owner == previous {
		t.Fatalf("reclaimed %+v %v", next, err)
	}
	if err := repository.finishDelivery(t.Context(), delivery{id: next.id, owner: previous}, deliveryResult{delivered: true}); err != nil {
		t.Fatal(err)
	}
	if err := repository.finishDelivery(t.Context(), next, deliveryResult{code: "http_409:check_conflict"}); err != nil {
		t.Fatal(err)
	}
	if err := repository.RetryCorrection(t.Context(), next.id, "operator", "verified conflict"); err != nil {
		t.Fatal(err)
	}
	var prior string
	if err := pool.QueryRow(t.Context(), "SELECT prior_error FROM app.correction_retry_audit WHERE appeal_id=$1", next.id).Scan(&prior); err != nil || prior != "http_409:check_conflict" {
		t.Fatalf("retry audit %q %v", prior, err)
	}
}
