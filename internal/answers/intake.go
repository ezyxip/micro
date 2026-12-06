// Package answers owns accepted answer sheets and their review state.
package answers

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	ErrIntakeClosed         = errors.New("answer intake is closed")
	ErrTeamNotAdmitted      = errors.New("team is not admitted")
	ErrIdempotencyConflict  = errors.New("idempotency key was used for different input")
	ErrTaskAlreadySubmitted = errors.New("task already submitted in this game")
	ErrNotFound             = errors.New("answer sheet or check version not found")
)

type GameScope struct {
	TournamentID        string `json:"tournamentId"`
	GameID              string `json:"gameId"`
	TeamParticipationID string `json:"teamParticipationId"`
}

type Answer struct {
	TaskCode string `json:"taskCode"`
	Value    string `json:"value"`
}

type IntakeInput struct {
	GameScope
	Answers []Answer `json:"answers"`
}

type AnswerSheet struct {
	IntakeInput
	ID         string    `json:"id"`
	AcceptedBy string    `json:"acceptedBy"`
	AcceptedAt time.Time `json:"acceptedAt"`
}

type FieldError struct {
	Field string `json:"field"`
	Code  string `json:"code"`
}

type ValidationError struct {
	Fields []FieldError `json:"fields"`
}

func (e *ValidationError) Error() string { return "invalid answers input" }

type IntakeRules interface {
	IntakeOpen(context.Context, GameScope, time.Time) (bool, error)
	TeamAdmitted(context.Context, GameScope) (bool, error)
}

type IntakeStore interface {
	// Accept checks for a prior key, then verifies and persists a fresh sheet atomically.
	// A replay bypasses mutable eligibility checks and returns the originally accepted sheet.
	// The eligibility callback runs under the transaction lock and must only read local rules.
	Accept(context.Context, AnswerSheet, string, [32]byte, func(context.Context) error) (IntakeResult, error)
}

type IntakeResult struct {
	Sheet  AnswerSheet
	Replay bool
}

type Intake struct {
	Store IntakeStore
	Rules IntakeRules
}

func (service Intake) Submit(ctx context.Context, input IntakeInput, actorID, key string, now time.Time) (IntakeResult, error) {
	if fields := IntakeErrors(input, actorID, key); len(fields) > 0 {
		return IntakeResult{}, &ValidationError{Fields: fields}
	}

	input.Answers = slices.Clone(input.Answers)
	slices.SortFunc(input.Answers, func(a, b Answer) int { return strings.Compare(a.TaskCode, b.TaskCode) })
	data, err := marshalIntakeFingerprint(input)
	if err != nil {
		return IntakeResult{}, fmt.Errorf("canonicalize answer sheet: %w", err)
	}
	sheet := AnswerSheet{IntakeInput: input, ID: rand.Text(), AcceptedBy: actorID, AcceptedAt: now.UTC().Truncate(time.Microsecond)}
	return service.Store.Accept(ctx, sheet, key, sha256.Sum256(data), func(ctx context.Context) error {
		open, err := service.Rules.IntakeOpen(ctx, input.GameScope, now)
		if err != nil {
			return err
		}
		if !open {
			return ErrIntakeClosed
		}
		admitted, err := service.Rules.TeamAdmitted(ctx, input.GameScope)
		if err != nil {
			return err
		}
		if !admitted {
			return ErrTeamNotAdmitted
		}
		return nil
	})
}

// IntakeErrors supplies field validation to callers that also validate transport presence.
func IntakeErrors(input IntakeInput, actorID, key string) []FieldError {
	var fields []FieldError
	for _, field := range []struct{ name, value string }{
		{"tournamentId", input.TournamentID}, {"gameId", input.GameID}, {"teamParticipationId", input.TeamParticipationID},
		{"actorId", actorID}, {"idempotencyKey", key},
	} {
		if !ValidID(field.value) {
			fields = append(fields, FieldError{field.name, "invalid_identifier"})
		}
	}
	if len(input.Answers) == 0 {
		fields = append(fields, FieldError{"answers", "required"})
	}
	seen := make(map[string]bool, len(input.Answers))
	for index, answer := range input.Answers {
		field := fmt.Sprintf("answers[%d].taskCode", index)
		switch {
		case !ValidID(answer.TaskCode):
			fields = append(fields, FieldError{field, "invalid_identifier"})
		case seen[answer.TaskCode]:
			fields = append(fields, FieldError{field, "duplicate_task"})
		}
		if !utf8.ValidString(answer.Value) || strings.ContainsRune(answer.Value, 0) {
			fields = append(fields, FieldError{fmt.Sprintf("answers[%d].value", index), "invalid_text"})
		}
		seen[answer.TaskCode] = true
	}
	return fields
}

// ValidID defines the accepted form of an opaque identifier in answers.
func ValidID(value string) bool {
	return value != "" && utf8.ValidString(value) && len(value) <= 256 && strings.TrimSpace(value) == value && !strings.ContainsRune(value, 0)
}

// These field names and their order match already persisted v1 fingerprints.
func marshalIntakeFingerprint(input IntakeInput) ([]byte, error) {
	type answerV1 struct {
		TaskCode string `json:"taskCode"`
		Value    string `json:"value"`
	}
	type payloadV1 struct {
		TournamentID        string     `json:"tournamentId"`
		GameID              string     `json:"gameId"`
		TeamParticipationID string     `json:"teamParticipationId"`
		Answers             []answerV1 `json:"answers"`
	}
	payload := payloadV1{input.TournamentID, input.GameID, input.TeamParticipationID, make([]answerV1, 0, len(input.Answers))}
	for _, answer := range input.Answers {
		payload.Answers = append(payload.Answers, answerV1{answer.TaskCode, answer.Value})
	}
	return json.Marshal(payload)
}
