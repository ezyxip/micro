//go:build integration

package appeals

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgresAppealLifecycle(t *testing.T) {
	dsn := os.Getenv("TEST_APPEALS_DSN")
	if dsn == "" {
		t.Fatal("TEST_APPEALS_DSN is required")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal("invalid appeals test DB")
	}
	t.Cleanup(pool.Close)
	tournament := rand.Text()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := pool.Exec(ctx, "DELETE FROM app.appeals WHERE tournament_id=$1", tournament); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	store := NewPostgres(pool)
	deps := testDependencies{exists: true, open: true}
	service := Intake{Store: store, Versions: deps, Window: deps}
	submission := Submission{Scope: Scope{tournament, "team"}, ContestedVersionID: "v1", Reason: "Review"}
	now := time.Now()
	reject, _, err := service.Submit(ctx, submission, "lead", "key1", now)
	if err != nil {
		t.Fatal(err)
	}
	if got, replay, err := service.Submit(ctx, submission, "lead", "key1", now); err != nil || !replay || got.ID != reject.ID {
		t.Fatalf("replay %v %+v", err, got)
	}
	if _, _, err := service.Submit(ctx, submission, "lead", "different-key", now); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate %v", err)
	}
	if _, err := store.Decide(ctx, tournament, reject.ID, DecisionInput{Status: Rejected, ActorID: "member", Reason: "Not justified", Now: now}); err != nil {
		t.Fatal(err)
	}
	submission.ContestedVersionID = "v2"
	type submissionResult struct {
		appeal Appeal
		err    error
	}
	concurrent := make(chan submissionResult, 2)
	start := make(chan struct{})
	for _, key := range []string{"key2", "key3"} {
		go func() {
			<-start
			created, _, err := service.Submit(ctx, submission, "lead", key, now)
			concurrent <- submissionResult{created, err}
		}()
	}
	close(start)
	first, second := <-concurrent, <-concurrent
	if second.err == nil {
		first, second = second, first
	}
	if first.err != nil || !errors.Is(second.err, ErrDuplicate) {
		t.Fatalf("concurrent duplicate: %+v %+v", first, second)
	}
	uphold := first.appeal
	var submissions int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM app.appeals WHERE tournament_id=$1 AND contested_version_id='v2'", tournament).Scan(&submissions); err != nil || submissions != 1 {
		t.Fatalf("concurrent submissions: %d %v", submissions, err)
	}
	cmd := DecisionInput{Status: Upheld, ActorID: "member", Now: now, Changes: []Change{{TaskCode: "q", Verdict: Patch[string]{Set: true, Value: "correct"}}}}
	outcomes := make(chan error, 2)
	for range 2 {
		go func() { _, err := store.Decide(ctx, tournament, uphold.ID, cmd); outcomes <- err }()
	}
	a, b := <-outcomes, <-outcomes
	if b == nil {
		a, b = b, a
	}
	if a != nil || !errors.Is(b, ErrDecided) {
		t.Fatalf("expected only one success, got %v and %v", a, b)
	}
	var count int
	err = pool.QueryRow(ctx, `SELECT count(*) FROM app.correction_outbox
		WHERE appeal_id IN ($1,$2) AND payload->>'contestedCheckVersionId'='v2'`, reject.ID, uphold.ID).Scan(&count)
	if err != nil || count != 1 {
		t.Fatalf("outbox count=%d err=%v", count, err)
	}
	err = pool.QueryRow(ctx, "SELECT count(*) FROM app.correction_outbox WHERE appeal_id=$1", reject.ID).Scan(&count)
	if err != nil || count != 0 {
		t.Fatalf("rejection created outbox record: %d %v", count, err)
	}

	earlier, later := reject.ID, uphold.ID
	if earlier < later {
		earlier, later = later, earlier
	}
	if _, err := pool.Exec(ctx, "UPDATE app.appeals SET submitted_at=$2 WHERE id=$1", earlier, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	items, err := store.List(ctx, submission.Scope, "", "")
	if err != nil || len(items) != 2 || items[0].ID != earlier || items[1].ID != later {
		t.Fatalf("submission order: %+v %v", items, err)
	}
	items, err = store.List(ctx, submission.Scope, "", earlier)
	if err != nil || len(items) != 1 || items[0].ID != later {
		t.Fatalf("cursor page: %+v %v", items, err)
	}
}
