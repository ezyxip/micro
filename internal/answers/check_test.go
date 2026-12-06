package answers

import (
	"errors"
	"testing"
	"time"
)

func TestCheckVersionHistory(t *testing.T) {
	now := time.Now()
	sheet := AnswerSheet{ID: "sheet", Answers: []Answer{{TaskCode: "q"}}}
	score := 0.25
	change := CheckChange{Findings: []CheckFinding{{TaskCode: "q", Verdict: "incorrect", Score: &score}}}
	if _, err := RecordCheck(AnswerSheet{}, nil, change, "judge", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("must reject a missing sheet, got %v", err)
	}
	first, err := RecordCheck(sheet, nil, change, "judge", now)
	if err != nil || first.Revision != 1 || first.PreviousVersionID != "" {
		t.Fatalf("invalid first check %+v, %v", first, err)
	}
	if _, err := RecordCheck(sheet, &first, change, "judge", now); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("must reject repeated initial check, got %v", err)
	}
	change.ExpectedRevision = 1
	if _, err := CorrectCheck(sheet, &first, change, "judge", now); err == nil {
		t.Fatal("must reject empty correction reason")
	}
	change.Reason = " revise answer "
	change.Findings[0].Verdict = "partial"
	score = 0.5
	second, err := CorrectCheck(sheet, &first, change, "judge2", now)
	if err != nil || second.Revision != 2 || second.PreviousVersionID != first.ID ||
		second.Reason != "revise answer" || first.Findings[0].Verdict != "incorrect" || first.Findings[0].Score == nil || *first.Findings[0].Score != 0.25 {
		t.Fatalf("unexpected second version %+v, %v", second, err)
	}
	if _, err := CorrectCheck(sheet, &second, change, "judge2", now); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("must reject stale correction, got %v", err)
	}
	change.ExpectedRevision = 2
	third, err := CorrectCheck(sheet, &second, change, "judge2", now)
	if err != nil || third.PreviousVersionID != second.ID || third.Revision != 3 {
		t.Fatalf("invalid third version %+v, %v", third, err)
	}
}

func TestCheckFindingsMatchSheet(t *testing.T) {
	sheet := AnswerSheet{ID: "sheet", Answers: []Answer{{TaskCode: "A"}, {TaskCode: "B"}}}
	negative := -1.0
	findings := []CheckFinding{{TaskCode: "A", Verdict: "wrong", Score: &negative}, {TaskCode: "A", Verdict: "correct"}, {TaskCode: "C", Verdict: "correct"}}
	_, err := RecordCheck(sheet, nil, CheckChange{Findings: findings}, "judge", time.Now())
	var invalid *ValidationError
	if !errors.As(err, &invalid) || len(invalid.Fields) != 5 {
		t.Fatalf("unexpected validation errors: %v %+v", err, invalid)
	}
}
