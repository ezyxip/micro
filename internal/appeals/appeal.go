// Package appeals owns the appeal and the commission's final decision.
package appeals

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

var (
	ErrInvalid      = errors.New("invalid appeal data")
	ErrNotFound     = errors.New("appeal or contested version not found")
	ErrWindowClosed = errors.New("appeal window closed")
	ErrDuplicate    = errors.New("the check version already has an appeal")
	ErrIdempotency  = errors.New("idempotency key reused with different input")
	ErrDecided      = errors.New("appeal already decided")
)

type Scope struct {
	TournamentID        string `json:"tournamentId"`
	TeamParticipationID string `json:"teamParticipationId"`
}

type Submission struct {
	Scope
	ContestedVersionID string `json:"contestedCheckVersionId"`
	Reason             string `json:"reason,omitempty"`
}

type Status string

const (
	Submitted Status = "submitted"
	Upheld    Status = "upheld"
	Rejected  Status = "rejected"
)

type Appeal struct {
	ID string `json:"appealId"`
	Submission
	GameID      string    `json:"gameId"`
	SubmittedBy string    `json:"submittedBy"`
	SubmittedAt time.Time `json:"submittedAt"`
	Status      Status    `json:"status"`
}

type VersionReader interface {
	GameForVersion(context.Context, Scope, string) (string, error)
}

type Window interface {
	Open(context.Context, string, string, time.Time) (bool, error)
}

type SubmissionStore interface {
	// Submit resolves and saves a new appeal after checking for an idempotent replay.
	Submit(context.Context, Appeal, string, [32]byte, func(context.Context) (string, error)) (Appeal, bool, error)
}

type Intake struct {
	Store    SubmissionStore
	Versions VersionReader
	Window   Window
}

func (i Intake) Submit(ctx context.Context, input Submission, actor, key string, now time.Time) (Appeal, bool, error) {
	input.Reason = strings.TrimSpace(input.Reason)
	if !ValidID(input.TournamentID) || !ValidID(input.TeamParticipationID) || !ValidID(input.ContestedVersionID) ||
		!ValidID(actor) || !ValidID(key) || strings.ContainsRune(input.Reason, 0) {
		return Appeal{}, false, ErrInvalid
	}
	data, err := json.Marshal(input)
	if err != nil {
		return Appeal{}, false, err
	}
	draft := Appeal{ID: rand.Text(), Submission: input, SubmittedBy: actor,
		SubmittedAt: now.UTC().Truncate(time.Microsecond), Status: Submitted}
	return i.Store.Submit(ctx, draft, key, sha256.Sum256(data), func(ctx context.Context) (string, error) {
		game, err := i.Versions.GameForVersion(ctx, input.Scope, input.ContestedVersionID)
		if err != nil {
			return "", err
		}
		if !ValidID(game) {
			return "", ErrNotFound
		}
		open, err := i.Window.Open(ctx, input.TournamentID, game, now)
		if err != nil {
			return "", err
		}
		if !open {
			return "", ErrWindowClosed
		}
		return game, nil
	})
}

type Change struct {
	TaskCode string          `json:"taskCode"`
	Verdict  json.RawMessage `json:"verdict,omitempty"`
	Score    json.RawMessage `json:"score,omitempty"`
	Comment  json.RawMessage `json:"comment,omitempty"`
}

type Decision struct {
	ActorID   string    `json:"actorId"`
	DecidedAt time.Time `json:"decidedAt"`
	Changes   []Change  `json:"changes,omitempty"`
	Reason    string    `json:"reason,omitempty"`
}

// Decide returns the final decision for a submitted appeal. On rejection no repair is produced.
func Decide(current Appeal, status Status, actor, reason string, changes []Change, now time.Time) (Decision, error) {
	if current.Status != Submitted {
		return Decision{}, ErrDecided
	}
	reason = strings.TrimSpace(reason)
	if !ValidID(actor) || strings.ContainsRune(reason, 0) {
		return Decision{}, ErrInvalid
	}
	switch status {
	case Rejected:
		if reason == "" || len(changes) != 0 {
			return Decision{}, ErrInvalid
		}
	case Upheld:
		if len(changes) == 0 {
			return Decision{}, ErrInvalid
		}
	default:
		return Decision{}, ErrInvalid
	}
	changes = slices.Clone(changes)
	seen := make(map[string]bool, len(changes))
	for idx, patch := range changes {
		if !ValidID(patch.TaskCode) || seen[patch.TaskCode] || !patch.valid() {
			return Decision{}, ErrInvalid
		}
		seen[patch.TaskCode] = true
		changes[idx].Verdict = bytes.Clone(patch.Verdict)
		changes[idx].Score = bytes.Clone(patch.Score)
		changes[idx].Comment = bytes.Clone(patch.Comment)
	}
	return Decision{ActorID: actor, DecidedAt: now.UTC().Truncate(time.Microsecond), Changes: changes, Reason: reason}, nil
}

func (p Change) valid() bool {
	if len(p.Verdict)+len(p.Score)+len(p.Comment) == 0 {
		return false
	}
	if len(p.Verdict) != 0 {
		var verdict string
		if err := json.Unmarshal(p.Verdict, &verdict); err != nil ||
			(verdict != "correct" && verdict != "incorrect" && verdict != "partial") {
			return false
		}
	}
	if len(p.Score) != 0 {
		var score *float64
		if err := json.Unmarshal(p.Score, &score); err != nil || (score != nil && *score < 0) {
			return false
		}
	}
	if len(p.Comment) != 0 {
		var comment string
		if err := json.Unmarshal(p.Comment, &comment); err != nil || strings.ContainsRune(comment, 0) {
			return false
		}
	}
	return true
}

func ValidID(id string) bool {
	return id != "" && len(id) <= 256 && strings.TrimSpace(id) == id && !strings.ContainsRune(id, 0)
}
