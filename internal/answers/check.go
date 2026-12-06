package answers

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

var ErrRevisionConflict = errors.New("check revision has changed")

type CheckFinding struct {
	TaskCode string   `json:"taskCode"`
	Verdict  string   `json:"verdict"`
	Score    *float64 `json:"score,omitempty"`
	Comment  string   `json:"comment,omitempty"`
}

type CheckChange struct {
	ExpectedRevision int64          `json:"expectedRevision"`
	Findings         []CheckFinding `json:"findings"`
	Reason           string         `json:"reason,omitempty"`
}

type CheckVersion struct {
	ID                string         `json:"checkVersionId"`
	AnswerSheetID     string         `json:"answerSheetId"`
	Revision          int64          `json:"revision"`
	AppealID          string         `json:"appealId,omitempty"`
	PreviousVersionID string         `json:"previousCheckVersionId,omitempty"`
	Findings          []CheckFinding `json:"findings"`
	AuthorID          string         `json:"actorId"`
	Reason            string         `json:"reason,omitempty"`
	RecordedAt        time.Time      `json:"recordedAt"`
}

func RecordCheck(sheet AnswerSheet, current *CheckVersion, change CheckChange, actorID string, now time.Time) (CheckVersion, error) {
	if current != nil || change.ExpectedRevision != 0 {
		return CheckVersion{}, ErrRevisionConflict
	}
	return newCheckVersion(sheet, change, actorID, now)
}

func CorrectCheck(sheet AnswerSheet, current *CheckVersion, change CheckChange, actorID string, now time.Time) (CheckVersion, error) {
	if sheet.ID == "" || current == nil || current.AnswerSheetID != sheet.ID {
		return CheckVersion{}, ErrNotFound
	}
	if change.ExpectedRevision != current.Revision {
		return CheckVersion{}, ErrRevisionConflict
	}
	change.Reason = strings.TrimSpace(change.Reason)
	if change.Reason == "" {
		return CheckVersion{}, &ValidationError{Fields: []FieldError{{"reason", "required"}}}
	}
	if strings.ContainsRune(change.Reason, 0) {
		return CheckVersion{}, &ValidationError{Fields: []FieldError{{"reason", "invalid_text"}}}
	}
	next, err := newCheckVersion(sheet, change, actorID, now)
	if err != nil {
		return CheckVersion{}, err
	}
	next.Revision = current.Revision + 1
	next.PreviousVersionID = current.ID
	next.Reason = change.Reason
	return next, nil
}

func newCheckVersion(sheet AnswerSheet, change CheckChange, actorID string, now time.Time) (CheckVersion, error) {
	if sheet.ID == "" {
		return CheckVersion{}, ErrNotFound
	}
	fields := findingErrors(sheet.Answers, change.Findings)
	if !ValidID(actorID) {
		fields = append(fields, FieldError{"actorId", "invalid_identifier"})
	}
	if len(fields) > 0 {
		return CheckVersion{}, &ValidationError{Fields: fields}
	}
	findings := slices.Clone(change.Findings)
	for index := range findings {
		if score := findings[index].Score; score != nil {
			value := *score
			findings[index].Score = &value
		}
	}
	slices.SortFunc(findings, func(a, b CheckFinding) int { return strings.Compare(a.TaskCode, b.TaskCode) })
	return CheckVersion{
		ID: rand.Text(), AnswerSheetID: sheet.ID, Revision: 1, Findings: findings,
		AuthorID: actorID, RecordedAt: now.UTC().Truncate(time.Microsecond),
	}, nil
}

func findingErrors(answers []Answer, findings []CheckFinding) []FieldError {
	var fields []FieldError
	expected := make(map[string]bool, len(answers))
	for _, answer := range answers {
		expected[answer.TaskCode] = true
	}
	seen := make(map[string]bool, len(findings))
	for i, finding := range findings {
		field := fmt.Sprintf("findings[%d]", i)
		switch {
		case seen[finding.TaskCode]:
			fields = append(fields, FieldError{field + ".taskCode", "duplicate_task"})
		case !expected[finding.TaskCode]:
			fields = append(fields, FieldError{field + ".taskCode", "unknown_task"})
		default:
			delete(expected, finding.TaskCode)
		}
		seen[finding.TaskCode] = true
		if !validVerdict(finding.Verdict) {
			fields = append(fields, FieldError{field + ".verdict", "invalid_verdict"})
		}
		if score := finding.Score; score != nil && (*score < 0 || math.IsNaN(*score) || math.IsInf(*score, 0)) {
			fields = append(fields, FieldError{field + ".score", "invalid_score"})
		}
		if strings.ContainsRune(finding.Comment, 0) {
			fields = append(fields, FieldError{field + ".comment", "invalid_text"})
		}
	}
	if len(expected) > 0 {
		fields = append(fields, FieldError{"findings", "missing_task"})
	}
	return fields
}

func validVerdict(verdict string) bool {
    switch verdict {
    case "correct", "incorrect", "partial":
        return true
    default:
        return false
    }
}
