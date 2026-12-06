package answers

import (
	"context"
	"errors"
	"testing"
	"time"
)

type memoryIntake struct {
	sheet       AnswerSheet
	fingerprint [32]byte
}

func (m *memoryIntake) Accept(ctx context.Context, candidate AnswerSheet, _ string, fingerprint [32]byte, verify func(context.Context) error) (IntakeResult, error) {
	if m.sheet.ID != "" {
		if m.fingerprint != fingerprint {
			return IntakeResult{}, ErrIdempotencyConflict
		}
		return IntakeResult{Sheet: m.sheet, Replay: true}, nil
	}
	if err := verify(ctx); err != nil {
		return IntakeResult{}, err
	}
	m.sheet, m.fingerprint = candidate, fingerprint
	return IntakeResult{Sheet: candidate}, nil
}

type fixedRules struct{ open, admitted bool }

func (r *fixedRules) IntakeOpen(context.Context, GameScope, time.Time) (bool, error) {
	return r.open, nil
}

func (r *fixedRules) TeamAdmitted(context.Context, GameScope) (bool, error) {
	return r.admitted, nil
}

func TestIntakeRejectsInvalidInputWithoutAccepting(t *testing.T) {
	store := &memoryIntake{}
	intake := Intake{Store: store, Rules: &fixedRules{}}
	input := IntakeInput{Answers: []Answer{{}, {TaskCode: "q"}, {TaskCode: "q"}}}
	_, err := intake.Submit(t.Context(), input, "", "", time.Now())
	var invalid *ValidationError
	if !errors.As(err, &invalid) || len(invalid.Fields) != 7 || store.sheet.ID != "" {
		t.Fatalf("unexpected validation result: %v %+v", err, invalid)
	}
}

func TestIntakeEligibilityAndIdempotency(t *testing.T) {
	store := &memoryIntake{}
	rules := &fixedRules{}
	intake := Intake{Store: store, Rules: rules}
	input := IntakeInput{GameScope: GameScope{"t", "g", "team"}, Answers: []Answer{
		{TaskCode: "q2", Value: "2"}, {TaskCode: "q1", Value: ""},
	}}
	ctx, now := t.Context(), time.Now()
	if _, err := intake.Submit(ctx, input, "operator", "key", now); !errors.Is(err, ErrIntakeClosed) || store.sheet.ID != "" {
		t.Fatalf("closed intake persisted a sheet or returned %v", err)
	}
	rules.open = true
	if _, err := intake.Submit(ctx, input, "operator", "key", now); !errors.Is(err, ErrTeamNotAdmitted) || store.sheet.ID != "" {
		t.Fatalf("unadmitted team persisted a sheet or returned %v", err)
	}
	rules.admitted = true
	result, err := intake.Submit(ctx, input, "operator", "key", now)
	if err != nil || result.Replay || result.Sheet.ID == "" || result.Sheet.Answers[0].TaskCode != "q1" {
		t.Fatalf("invalid accepted sheet: %+v %v", result, err)
	}
	rules.open = false
	input.Answers[0], input.Answers[1] = input.Answers[1], input.Answers[0]
	replay, err := intake.Submit(ctx, input, "operator", "key", now.Add(time.Hour))
	if err != nil || !replay.Replay || result.Sheet.ID != replay.Sheet.ID {
		t.Fatalf("replay did not return original sheet: %+v %v", replay, err)
	}
	input.Answers[0].Value = "changed"
	if _, err := intake.Submit(ctx, input, "operator", "key", now); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("expected idempotency conflict, got %v", err)
	}
}

func TestIntakeRejectsInvalidText(t *testing.T) {
	store := &memoryIntake{}
	intake := Intake{Store: store, Rules: &fixedRules{open: true, admitted: true}}
	for _, value := range []string{"bad\xff", "bad\x00"} {
		input := IntakeInput{GameScope: GameScope{"t", "g", "team"}, Answers: []Answer{{TaskCode: "q", Value: value}}}
		_, err := intake.Submit(t.Context(), input, "operator", "key", time.Now())
		var invalid *ValidationError
		if !errors.As(err, &invalid) || len(invalid.Fields) != 1 || invalid.Fields[0] != (FieldError{"answers[0].value", "invalid_text"}) || store.sheet.ID != "" {
			t.Fatalf("value %q: validation=%+v error=%v persisted=%q", value, invalid, err, store.sheet.ID)
		}
	}
}

func TestIntakeFingerprintV1(t *testing.T) {
	input := IntakeInput{GameScope: GameScope{"t", "g", "team"}, Answers: []Answer{{TaskCode: "q", Value: "<"}}}
	data, err := marshalIntakeFingerprint(input)
	const previous = `{"tournamentId":"t","gameId":"g","teamParticipationId":"team","answers":[{"taskCode":"q","value":"\u003c"}]}`
	if err != nil || string(data) != previous {
		t.Fatalf("fingerprint payload=%s, error=%v", data, err)
	}
}
