package answers

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"time"
)

var ErrCheckConflict = errors.New("appealed fields were modified after the contested version")

// PatchField distinguishes a missing value from an explicit null.
type PatchField[T any] struct {
	Present bool
	Null    bool
	Value   T
}

func (f *PatchField[T]) UnmarshalJSON(data []byte) error {
	*f = PatchField[T]{Present: true, Null: bytes.Equal(data, []byte("null"))}
	return json.Unmarshal(data, &f.Value)
}

type FindingPatch struct {
	TaskCode string              `json:"taskCode"`
	Verdict  PatchField[string]  `json:"verdict"`
	Score    PatchField[float64] `json:"score"`
	Comment  PatchField[string]  `json:"comment"`
}

type AppealCorrection struct {
	TournamentID        string `json:"tournamentId"`
	TeamParticipationID string `json:"teamParticipationId"`
	ContestedVersionID  string `json:"contestedCheckVersionId"`
	Decision            struct {
		ActorID   string         `json:"actorId"`
		DecidedAt time.Time      `json:"decidedAt"`
		Changes   []FindingPatch `json:"changes"`
	} `json:"decision"`
}

func (cmd *AppealCorrection) normalize(id string) error {
	if !ValidID(id) || !ValidID(cmd.TournamentID) || !ValidID(cmd.TeamParticipationID) ||
		!ValidID(cmd.ContestedVersionID) || !ValidID(cmd.Decision.ActorID) ||
		cmd.Decision.DecidedAt.IsZero() || len(cmd.Decision.Changes) == 0 {
		return invalidPatch()
	}
	cmd.Decision.DecidedAt = cmd.Decision.DecidedAt.UTC()
	cmd.Decision.Changes = slices.Clone(cmd.Decision.Changes)
	slices.SortFunc(cmd.Decision.Changes, func(a, b FindingPatch) int { return strings.Compare(a.TaskCode, b.TaskCode) })
	for i, p := range cmd.Decision.Changes {
		if !ValidID(p.TaskCode) || (i > 0 && p.TaskCode == cmd.Decision.Changes[i-1].TaskCode) ||
			(!p.Verdict.Present && !p.Score.Present && !p.Comment.Present) {
			return invalidPatch()
		}
		if p.Verdict.Present && (p.Verdict.Null || !validVerdict(p.Verdict.Value)) {
			return invalidPatch()
		}
		if p.Score.Present && (p.Score.Value < 0 || math.IsNaN(p.Score.Value) || math.IsInf(p.Score.Value, 0)) {
			return invalidPatch()
		}
		if p.Comment.Present && strings.ContainsRune(p.Comment.Value, 0) {
			return invalidPatch()
		}
	}
	return nil
}

func invalidPatch() error {
	return &ValidationError{Fields: []FieldError{{"decision.changes", "invalid_patch"}}}
}

func applyPatches(contested, latest []CheckFinding, changes []FindingPatch) ([]CheckFinding, error) {
	original := make(map[string]CheckFinding, len(contested))
	index := make(map[string]int, len(latest))
	for _, f := range contested {
		original[f.TaskCode] = f
	}
	for i, f := range latest {
		index[f.TaskCode] = i
	}
	result := slices.Clone(latest)
	for _, patch := range changes {
		old, ok1 := original[patch.TaskCode]
		i, ok2 := index[patch.TaskCode]
		if !ok1 || !ok2 {
			return nil, invalidPatch()
		}
		current := &result[i]
		if patch.Verdict.Present {
			if current.Verdict != old.Verdict && current.Verdict != patch.Verdict.Value {
				return nil, ErrCheckConflict
			}
			current.Verdict = patch.Verdict.Value
		}
		if patch.Comment.Present {
			if current.Comment != old.Comment && current.Comment != patch.Comment.Value {
				return nil, ErrCheckConflict
			}
			current.Comment = patch.Comment.Value
		}
		if patch.Score.Present {
			var target *float64
			if !patch.Score.Null {
				target = &patch.Score.Value
			}
			if !sameScore(current.Score, old.Score) && !sameScore(current.Score, target) {
				return nil, ErrCheckConflict
			}
			current.Score = target
		}
	}
	return result, nil
}

func sameScore(a, b *float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// The hash format preserves the field order and names of stored v1 hashes.
type fingerprintField[T any] struct {
	Present bool `json:"Present"`
	Null    bool `json:"Null"`
	Value   T    `json:"Value"`
}

func correctionFingerprint(cmd AppealCorrection) ([]byte, error) {
	type patchV1 struct {
		TaskCode string                    `json:"taskCode"`
		Verdict  fingerprintField[string]  `json:"verdict"`
		Score    fingerprintField[float64] `json:"score"`
		Comment  fingerprintField[string]  `json:"comment"`
	}
	type decisionV1 struct {
		ActorID   string    `json:"actorId"`
		DecidedAt time.Time `json:"decidedAt"`
		Changes   []patchV1 `json:"changes"`
	}
	payload := struct {
		TournamentID        string     `json:"tournamentId"`
		TeamParticipationID string     `json:"teamParticipationId"`
		ContestedVersionID  string     `json:"contestedCheckVersionId"`
		Decision            decisionV1 `json:"decision"`
	}{cmd.TournamentID, cmd.TeamParticipationID, cmd.ContestedVersionID,
		decisionV1{cmd.Decision.ActorID, cmd.Decision.DecidedAt, make([]patchV1, 0, len(cmd.Decision.Changes))}}
	for _, patch := range cmd.Decision.Changes {
		payload.Decision.Changes = append(payload.Decision.Changes, patchV1{
			patch.TaskCode,
			fingerprintField[string]{patch.Verdict.Present, patch.Verdict.Null, patch.Verdict.Value},
			fingerprintField[float64]{patch.Score.Present, patch.Score.Null, patch.Score.Value},
			fingerprintField[string]{patch.Comment.Present, patch.Comment.Null, patch.Comment.Value},
		})
	}
	return json.Marshal(payload)
}
