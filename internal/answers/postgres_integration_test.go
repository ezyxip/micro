//go:build integration

package answers

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func testRepository(t *testing.T) (*Postgres, GameScope) {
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
	scope := GameScope{TournamentID: rand.Text(), GameID: "game", TeamParticipationID: "team"}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := pool.Exec(ctx, "DELETE FROM app.answer_sheets WHERE tournament_id=$1", scope.TournamentID); err != nil {
			t.Error(err)
		}
	})
	return NewPostgres(pool), scope
}

func TestIntakePostgresReplay(t *testing.T) {
	store, scope := testRepository(t)
	intake := Intake{Store: store, Rules: &fixedRules{open: true, admitted: true}}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	input := IntakeInput{GameScope: scope, Answers: []Answer{{TaskCode: "q", Value: "v"}}}
	if _, err := intake.Submit(ctx, IntakeInput{GameScope: scope}, "operator", "invalid", time.Now()); err == nil {
		t.Fatal("accepted invalid input")
	}
	type outcome struct {
		result IntakeResult
		err    error
	}
	results := make(chan outcome, 2)
	for range 2 {
		go func() {
			result, err := intake.Submit(ctx, input, "operator", "key", time.Now())
			results <- outcome{result, err}
		}()
	}
	first, second := <-results, <-results
	if first.err != nil || second.err != nil || first.result.Sheet.ID == "" ||
		first.result.Sheet.ID != second.result.Sheet.ID || first.result.Replay == second.result.Replay {
		t.Fatalf("expected one accepted sheet, got %+v and %+v", first, second)
	}
	input.Answers[0].Value = "different"
	if _, err := intake.Submit(ctx, input, "operator", "key", time.Now()); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("expected content conflict, got %v", err)
	}
	input.Answers[0].TaskCode = "race"
	start := make(chan struct{})
	for _, key := range []string{"fast", "other"} {
		go func() {
			<-start
			result, err := intake.Submit(ctx, input, "operator", key, time.Now())
			results <- outcome{result, err}
		}()
	}
	close(start)
	first, second = <-results, <-results
	if second.err == nil {
		first, second = second, first
	}
	if first.err != nil || !errors.Is(second.err, ErrTaskAlreadySubmitted) {
		t.Fatalf("expected one winner and one task conflict: %+v %+v", first, second)
	}
	var sheets, keys int
	err := store.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM app.answer_sheets WHERE tournament_id=$1),
		(SELECT count(*) FROM app.intake_keys WHERE tournament_id=$1)`, scope.TournamentID).Scan(&sheets, &keys)
	if err != nil || sheets != 2 || keys != 2 {
		t.Fatalf("unexpected persisted rows: sheets=%d keys=%d err=%v", sheets, keys, err)
	}
	input.Answers[0].TaskCode = "q2"
	if _, err := intake.Submit(ctx, input, "operator", "third", time.Now()); err != nil {
		t.Fatalf("a second sheet with a distinct task should succeed: %v", err)
	}
}

func TestScanLockReleaseKeepsOperationResult(t *testing.T) {
	store, _ := testRepository(t)
	cfg := store.pool.Config()
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store = NewPostgresWithScanPool(store.pool, pool)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	id := rand.Text()
	if err := store.withScanLock(ctx, id, func(conn *pgxpool.Conn) error {
		if pool.Stat().AcquiredConns() != 1 || store.pool.Stat().AcquiredConns() != 0 {
			t.Error("upload lock did not use the isolated scan pool")
		}
		_, err := conn.Exec(ctx, "SELECT pg_advisory_unlock_all()")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.withScanLock(ctx, id, func(*pgxpool.Conn) error { return nil }); err != nil {
		t.Fatal(err)
	}
}
