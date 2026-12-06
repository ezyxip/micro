//go:build integration

package answers

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestApplyAppealConcurrentReplay(t *testing.T) {
	store, scope := testRepository(t)
	ctx, now := t.Context(), time.Now()
	intake := Intake{Store: store, Rules: &fixedRules{open: true, admitted: true}}
	accepted, err := intake.Submit(ctx, IntakeInput{GameScope: scope, Answers: []Answer{{TaskCode: "q"}, {TaskCode: "other"}}}, "operator", "key", now)
	if err != nil {
		t.Fatal(err)
	}
	cmd := CheckCommand{GameScope: scope, SheetID: accepted.Sheet.ID, ActorID: "judge", Now: now,
		CheckChange: CheckChange{Findings: []CheckFinding{{TaskCode: "q", Verdict: "incorrect"}, {TaskCode: "other", Verdict: "incorrect"}}}}
	original, err := store.Record(ctx, cmd)
	if err != nil {
		t.Fatal(err)
	}
	cmd.ExpectedRevision, cmd.Reason = 1, "later correction"
	cmd.Findings[1].Verdict = "partial"
	later, err := store.Correct(ctx, cmd)
	if err != nil {
		t.Fatal(err)
	}
	var appeal AppealCorrection
	appeal.TournamentID, appeal.TeamParticipationID = scope.TournamentID, scope.TeamParticipationID
	appeal.ContestedVersionID, appeal.Decision.ActorID, appeal.Decision.DecidedAt = "missing", "commission", now
	if err := json.Unmarshal([]byte(`[{"taskCode":"q","verdict":"correct"}]`), &appeal.Decision.Changes); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyAppeal(ctx, "a", appeal, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing version: %v", err)
	}
	appeal.ContestedVersionID = original.ID
	type result struct {
		id  string
		err error
	}
	ch := make(chan result, 2)
	for range 2 {
		go func() { id, err := store.ApplyAppeal(ctx, "a", appeal, now); ch <- result{id, err} }()
	}
	first, second := <-ch, <-ch
	if first.err != nil || second.err != nil || first.id == "" || first.id != second.id {
		t.Fatalf("unexpected results %+v %+v", first, second)
	}
	history, err := store.History(ctx, scope, cmd.SheetID, 0)
	if err != nil || len(history) != 3 || history[0].AppealID != "a" || history[0].PreviousVersionID != later.ID ||
		history[0].Findings[0].Verdict != "partial" || history[0].Findings[1].Verdict != "correct" {
		t.Fatalf("history=%+v %v", history, err)
	}
	appeal.Decision.Changes[0].Verdict.Value = "partial"
	if _, err := store.ApplyAppeal(ctx, "a", appeal, now); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("conflicting replay: %v", err)
	}
}
