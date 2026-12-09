//go:build integration

package answers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ezyxip/micro/internal/checkref"
)

func TestCheckPostgresLifecycle(t *testing.T) {
	store, scope := testRepository(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	input := IntakeInput{GameScope: scope, Answers: []Answer{{TaskCode: "q", Value: "v"}}}
	intake := Intake{Store: store, Rules: &fixedRules{open: true, admitted: true}}
	accepted, err := intake.Submit(ctx, input, "operator", "key", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	id := accepted.Sheet.ID
	queue, err := store.Queue(ctx, scope.TournamentID, scope.GameID, "")
	if err != nil || len(queue) != 1 || queue[0].SheetID != id {
		t.Fatalf("expected queued sheet, got %+v %v", queue, err)
	}
	cmd := CheckCommand{GameScope: scope, SheetID: id, ActorID: "judge", Now: time.Now(),
		CheckChange: CheckChange{Findings: []CheckFinding{{TaskCode: "q", Verdict: "incorrect"}}}}
	first, err := store.Record(ctx, cmd)
	if err != nil {
		t.Fatal(err)
	}
	cmd.ExpectedRevision, cmd.Reason = 1, "read again"
	cmd.Findings = []CheckFinding{{TaskCode: "q", Verdict: "correct"}}
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := store.Correct(ctx, cmd)
			results <- err
		}()
	}
	a, b := <-results, <-results
	if b == nil {
		a, b = b, a
	}
	if a != nil || !errors.Is(b, ErrRevisionConflict) {
		t.Fatalf("expected one success and one conflict, got %v and %v", a, b)
	}
	history, err := store.History(ctx, scope, id, 0)
	if err != nil || len(history) != 2 || history[0].Revision != 2 ||
		history[0].PreviousVersionID != first.ID || history[1].Findings[0].Verdict != "incorrect" {
		t.Fatalf("unexpected history %+v, %v", history, err)
	}
	ref, err := store.CheckReference(ctx, scope.TournamentID, scope.TeamParticipationID, history[0].ID)
	if err != nil || ref.SheetID != id || ref.GameID != scope.GameID {
		t.Fatalf("unexpected ref %+v, %v", ref, err)
	}
	if _, err := store.CheckReference(ctx, scope.TournamentID, "foreign", first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected scoped lookup to reject foreign team, got %v", err)
	}
	var events int
	err = store.pool.QueryRow(ctx, `SELECT count(*) FROM app.check_outbox o
		JOIN app.check_versions v ON v.id=o.check_version_id
		WHERE v.answer_sheet_id=$1 AND o.payload->>'type'='check.version_recorded'
		AND o.payload->>'checkVersionId'=v.id AND (o.payload->>'version')::bigint=v.revision`, id).Scan(&events)
	if err != nil || events != 2 {
		t.Fatalf("expected one outbox event per successful revision, got %d %v", events, err)
	}
	queue, err = store.Queue(ctx, scope.TournamentID, scope.GameID, "")
	if err != nil || len(queue) != 0 {
		t.Fatalf("reviewed sheet remained in queue: %+v %v", queue, err)
	}
}

func TestQueueCursor(t *testing.T) {
	store, scope := testRepository(t)
	intake := Intake{Store: store, Rules: &fixedRules{open: true, admitted: true}}
	now := time.Now()
	for _, task := range []string{"a", "b"} {
		if _, err := intake.Submit(t.Context(), IntakeInput{GameScope: scope, Answers: []Answer{{TaskCode: task}}}, "judge", task, now); err != nil {
			t.Fatal(err)
		}
	}
	queue, err := store.Queue(t.Context(), scope.TournamentID, scope.GameID, "")
	if err != nil || len(queue) != 2 || !queue[0].AcceptedAt.Equal(queue[1].AcceptedAt) || queue[0].SheetID >= queue[1].SheetID {
		t.Fatalf("queue=%+v err=%v", queue, err)
	}
	next, err := store.Queue(t.Context(), scope.TournamentID, scope.GameID, queue[0].SheetID)
	if err != nil || len(next) != 1 || next[0].SheetID != queue[1].SheetID {
		t.Fatalf("next=%+v err=%v", next, err)
	}
	for _, cursor := range []struct{ game, id string }{{scope.GameID, "missing"}, {"another", queue[0].SheetID}} {
		items, err := store.Queue(t.Context(), scope.TournamentID, cursor.game, cursor.id)
		if err != nil || len(items) != 0 {
			t.Fatalf("cursor=%+v items=%+v err=%v", cursor, items, err)
		}
	}
}

func TestOversizedReferenceRollsBackCheck(t *testing.T) {
	store, scope := testRepository(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	// Exercise the persistence guard directly, beyond the public request limit.
	input := IntakeInput{GameScope: scope}
	change := CheckChange{}
	for i := range 1450 {
		code := fmt.Sprintf("%s%04d", strings.Repeat("<", 252), i)
		input.Answers = append(input.Answers, Answer{TaskCode: code})
		change.Findings = append(change.Findings, CheckFinding{TaskCode: code, Verdict: "incorrect"})
	}
	now := time.Now()
	intake := Intake{Store: store, Rules: &fixedRules{open: true, admitted: true}}
	result, err := intake.Submit(ctx, input, "operator", "key", now)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Record(ctx, CheckCommand{GameScope: scope, SheetID: result.Sheet.ID, CheckChange: change, ActorID: "judge", Now: now})
	if !errors.Is(err, checkref.ErrTooLarge) {
		t.Fatalf("oversized reference: %v", err)
	}
	history, err := store.History(ctx, scope, result.Sheet.ID, 0)
	if err != nil || len(history) != 0 {
		t.Fatalf("check history after rejection: %v, %v", history, err)
	}
}
