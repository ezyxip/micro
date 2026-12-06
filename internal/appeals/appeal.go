// Package appeals owns the appeal and the commission's final decision.
package appeals

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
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

// Patch distinguishes an omitted field from a value or an explicit null.
type Patch[T any] struct {
	Set   bool
	Null  bool
	Value T
}

func (p Patch[T]) IsZero() bool { return !p.Set }

func (p Patch[T]) MarshalJSON() ([]byte, error) {
	if p.Null {
		return []byte("null"), nil
	}
	return json.Marshal(p.Value)
}

func (p *Patch[T]) UnmarshalJSON(data []byte) error {
	*p = Patch[T]{Set: true, Null: string(data) == "null"}
	return json.Unmarshal(data, &p.Value)
}

type Change struct {
	TaskCode string         `json:"taskCode"`
	Verdict  Patch[string]  `json:"verdict,omitzero"`
	Score    Patch[float64] `json:"score,omitzero"`
	Comment  Patch[string]  `json:"comment,omitzero"`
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
	for _, patch := range changes {
		if !ValidID(patch.TaskCode) || seen[patch.TaskCode] || !patch.valid() {
			return Decision{}, ErrInvalid
		}
		seen[patch.TaskCode] = true
	}
	return Decision{ActorID: actor, DecidedAt: now.UTC().Truncate(time.Microsecond), Changes: changes, Reason: reason}, nil
}

func (p Change) valid() bool {
	if !p.Verdict.Set && !p.Score.Set && !p.Comment.Set {
		return false
	}
	if p.Verdict.Set {
		switch p.Verdict.Value {
		case "correct", "incorrect", "partial":
			if p.Verdict.Null {
				return false
			}
		default:
			return false
		}
	}
	if p.Score.Set && !p.Score.Null && (p.Score.Value < 0 || math.IsNaN(p.Score.Value) || math.IsInf(p.Score.Value, 0)) {
		return false
	}
	return !p.Comment.Set || p.Comment.Null || (utf8.ValidString(p.Comment.Value) && !strings.ContainsRune(p.Comment.Value, 0))
}

func ValidID(id string) bool {
	return id != "" && len(id) <= 256 && utf8.ValidString(id) && strings.TrimSpace(id) == id && !strings.ContainsRune(id, 0)
}
