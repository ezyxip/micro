package appeals

import (
	"context"
	"errors"
	"testing"
	"time"
)

type testDependencies struct {
	exists bool
	open   bool
}

func (d testDependencies) GameForVersion(context.Context, Scope, string) (string, error) {
	if !d.exists {
		return "", ErrNotFound
	}
	return "game", nil
}

func (d testDependencies) Open(context.Context, string, string, time.Time) (bool, error) {
	return d.open, nil
}

func (d testDependencies) Submit(ctx context.Context, a Appeal, _ string, _ [32]byte, resolve func(context.Context) (string, error)) (Appeal, bool, error) {
	game, err := resolve(ctx)
	if err != nil {
		return Appeal{}, false, err
	}
	a.GameID = game
	return a, false, nil
}

func TestAppealPrerequisites(t *testing.T) {
	for _, tc := range []struct {
		name string
		deps testDependencies
		want error
	}{
		{"foreign version", testDependencies{}, ErrNotFound},
		{"closed", testDependencies{exists: true}, ErrWindowClosed},
		{"open", testDependencies{exists: true, open: true}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := Intake{Store: tc.deps, Versions: tc.deps, Window: tc.deps}
			got, _, err := service.Submit(t.Context(), Submission{Scope: Scope{"cup", "team"}, ContestedVersionID: "v1", Reason: "Verify score"}, "leader", "key", time.Now())
			if !errors.Is(err, tc.want) || (tc.want == nil && (got.GameID != "game" || got.Status != Submitted)) {
				t.Fatalf("appeal=%+v err=%v", got, err)
			}
		})
	}
}

func TestDecide(t *testing.T) {
	current := Appeal{Status: Submitted}
	now := time.Now()
	if _, err := Decide(current, Rejected, "commission", " ", nil, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty rejection reason: %v", err)
	}
	if got, err := Decide(current, Rejected, "commission", "outside rules", nil, now); err != nil || got.Reason != "outside rules" || len(got.Changes) != 0 {
		t.Fatalf("rejection=%+v err=%v", got, err)
	}
	patch := []Change{{TaskCode: "q", Verdict: Patch[string]{Set: true, Value: "correct"}, Score: Patch[float64]{Set: true, Null: true}, Comment: Patch[string]{Set: true, Null: true}}}
	if got, err := Decide(current, Upheld, "commission", "", patch, now); err != nil || len(got.Changes) != 1 {
		t.Fatalf("approval=%+v err=%v", got, err)
	}
	for _, invalid := range [][]Change{{patch[0], patch[0]}, {{TaskCode: "q"}}, {{TaskCode: "q", Verdict: Patch[string]{Set: true, Null: true}}}} {
		if _, err := Decide(current, Upheld, "commission", "", invalid, now); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid patch %+v: %v", invalid, err)
		}
	}
	current.Status = Upheld
	if _, err := Decide(current, Rejected, "commission", "changed mind", nil, now); !errors.Is(err, ErrDecided) {
		t.Fatalf("second decision: %v", err)
	}
}
