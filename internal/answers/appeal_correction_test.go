package answers

import (
	"errors"
	"testing"
)

func TestPatchRejectsChangedField(t *testing.T) {
	original := []CheckFinding{{TaskCode: "q", Verdict: "incorrect"}}
	latest := []CheckFinding{{TaskCode: "q", Verdict: "partial"}}
	patch := []FindingPatch{{TaskCode: "q", Verdict: PatchField[string]{Present: true, Value: "correct"}}}
	if _, err := applyPatches(original, latest, patch); !errors.Is(err, ErrCheckConflict) {
		t.Fatalf("wanted conflict, got %v", err)
	}
}
