package answers

import (
	"encoding/json"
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

func TestApplyPatchOptionalFields(t *testing.T) {
	a, b := 1.0, 2.0
	original := []CheckFinding{{TaskCode: "q", Score: &a, Comment: "old"}}
	noChange := FindingPatch{TaskCode: "q", Verdict: PatchField[string]{Present: true, Value: "correct"}}
	clear := FindingPatch{TaskCode: "q", Score: PatchField[float64]{Present: true, Null: true}, Comment: PatchField[string]{Present: true, Null: true}}
	got, err := applyPatches(original, original, []FindingPatch{noChange})
	if err != nil || !sameScore(got[0].Score, &a) || got[0].Comment != "old" {
		t.Fatalf("omitted fields: %+v %v", got, err)
	}
	got, err = applyPatches(original, original, []FindingPatch{clear})
	if err != nil || got[0].Score != nil || got[0].Comment != "" {
		t.Fatalf("clear: %+v %v", got, err)
	}
	for _, change := range []CheckFinding{{TaskCode: "q", Score: &b, Comment: "old"}, {TaskCode: "q", Score: &a, Comment: "changed"}} {
		if _, err := applyPatches(original, []CheckFinding{change}, []FindingPatch{clear}); !errors.Is(err, ErrCheckConflict) {
			t.Fatalf("conflicting field: %v", err)
		}
	}
}

func TestCorrectionFingerprintV1(t *testing.T) {
	var cmd AppealCorrection
	const input = `{"tournamentId":"t","teamParticipationId":"p","contestedCheckVersionId":"v1","decision":{"actorId":"judge","decidedAt":"2026-12-01T10:00:00Z","changes":[{"taskCode":"b","score":null},{"taskCode":"a","comment":"new"}]}}`
	if err := json.Unmarshal([]byte(input), &cmd); err != nil {
		t.Fatal(err)
	}
	reversed := cmd
	reversed.Decision.Changes = []FindingPatch{cmd.Decision.Changes[1], cmd.Decision.Changes[0]}
	if err := cmd.normalize("appeal"); err != nil {
		t.Fatal(err)
	}
	if err := reversed.normalize("appeal"); err != nil {
		t.Fatal(err)
	}
	old, err := json.Marshal(cmd)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []AppealCorrection{cmd, reversed} {
		got, err := correctionFingerprint(value)
		if err != nil || string(got) != string(old) {
			t.Fatalf("v1 fingerprint differed: %s %v", got, err)
		}
	}
}
