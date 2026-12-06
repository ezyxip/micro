package appeals

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Postgres struct{ pool *pgxpool.Pool }

func NewPostgres(pool *pgxpool.Pool) *Postgres { return &Postgres{pool: pool} }

const appealColumns = "id,tournament_id,game_id,team_participation_id,contested_version_id,reason,submitted_by,submitted_at,status"

func appealTargets(appeal *Appeal) []any {
	return []any{&appeal.ID, &appeal.TournamentID, &appeal.GameID, &appeal.TeamParticipationID,
		&appeal.ContestedVersionID, &appeal.Reason, &appeal.SubmittedBy, &appeal.SubmittedAt, &appeal.Status}
}

type rowReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func replayAppeal(ctx context.Context, db rowReader, tournamentID, key string, hash [32]byte) (Appeal, bool, error) {
	var result Appeal
	var priorHash []byte
	err := db.QueryRow(ctx, "SELECT "+appealColumns+",fingerprint FROM app.appeals WHERE tournament_id=$1 AND idempotency_key=$2",
		tournamentID, key).Scan(append(appealTargets(&result), &priorHash)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return Appeal{}, false, nil
	}
	if err != nil {
		return Appeal{}, false, fmt.Errorf("read appeal by idempotency key: %w", err)
	}
	if !bytes.Equal(hash[:], priorHash) {
		return Appeal{}, false, ErrIdempotency
	}
	result.SubmittedAt = result.SubmittedAt.UTC()
	return result, true, nil
}

func (p *Postgres) Submit(ctx context.Context, candidate Appeal, key string, hash [32]byte,
	resolve func(context.Context) (string, error)) (Appeal, bool, error) {
	if replay, found, err := replayAppeal(ctx, p.pool, candidate.TournamentID, key, hash); found || err != nil {
		return replay, found, err
	}
	game, resolveErr := resolve(ctx)
	var result Appeal
	var replay bool
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(json_build_array($1::text,$2::text)::text,0))`,
			candidate.TournamentID, key); err != nil {
			return fmt.Errorf("lock appeal idempotency key: %w", err)
		}
		prior, found, err := replayAppeal(ctx, tx, candidate.TournamentID, key, hash)
		if err != nil {
			return err
		}
		if found {
			result, replay = prior, true
			return nil
		}
		if resolveErr != nil {
			return resolveErr
		}
		result = candidate
		result.GameID = game
		_, err = tx.Exec(ctx, `INSERT INTO app.appeals(`+appealColumns+`,idempotency_key,fingerprint)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`, result.ID, result.TournamentID, result.GameID,
			result.TeamParticipationID, result.ContestedVersionID, result.Reason, result.SubmittedBy,
			result.SubmittedAt, result.Status, key, hash[:])
		if violation, ok := errors.AsType[*pgconn.PgError](err); ok && violation.Code == "23505" && violation.ConstraintName == "appeal_per_version" {
			return ErrDuplicate
		}
		if err != nil {
			return fmt.Errorf("insert appeal: %w", err)
		}
		return nil
	})
	if err != nil {
		return Appeal{}, false, err
	}
	return result, replay, nil
}

type DecisionInput struct {
	Status  Status
	ActorID string
	Reason  string
	Changes []Change
	Now     time.Time
}

type Resolution struct {
	Appeal   Appeal   `json:"appeal"`
	Decision Decision `json:"decision"`
}

func (p *Postgres) Decide(ctx context.Context, tournamentID, id string, input DecisionInput) (Resolution, error) {
	var result Resolution
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		current := &result.Appeal
		err := tx.QueryRow(ctx, "SELECT "+appealColumns+" FROM app.appeals WHERE tournament_id=$1 AND id=$2 FOR UPDATE",
			tournamentID, id).Scan(appealTargets(current)...)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		decision, err := Decide(*current, input.Status, input.ActorID, input.Reason, input.Changes, input.Now)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO app.appeal_decisions(appeal_id,resolution,decision,decided_at)
			VALUES($1,$2,$3,$4)`, id, input.Status, decision, decision.DecidedAt); err != nil {
			return fmt.Errorf("insert commission decision: %w", err)
		}
		if _, err := tx.Exec(ctx, "UPDATE app.appeals SET status=$2 WHERE id=$1", id, input.Status); err != nil {
			return fmt.Errorf("update appeal status: %w", err)
		}
		if input.Status == Upheld {
			payload, err := marshalCorrectionV1(*current, decision)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO app.correction_outbox(appeal_id,payload,available_at)
				VALUES($1,$2,$3)`, id, payload, decision.DecidedAt); err != nil {
				return fmt.Errorf("enqueue correction: %w", err)
			}
		}
		current.Status = input.Status
		current.SubmittedAt = current.SubmittedAt.UTC()
		result.Decision = decision
		return nil
	})
	if err != nil {
		return Resolution{}, err
	}
	return result, nil
}

var ErrCorrectionTooLarge = errors.New("correction command exceeds size limit")

func marshalCorrectionV1(appeal Appeal, d Decision) ([]byte, error) {
	type patchV1 struct {
		TaskCode string         `json:"taskCode"`
		Verdict  Patch[string]  `json:"verdict,omitzero"`
		Score    Patch[float64] `json:"score,omitzero"`
		Comment  Patch[string]  `json:"comment,omitzero"`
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
	}{appeal.TournamentID, appeal.TeamParticipationID, appeal.ContestedVersionID,
		decisionV1{d.ActorID, d.DecidedAt, make([]patchV1, 0, len(d.Changes))}}
	for _, patch := range d.Changes {
		payload.Decision.Changes = append(payload.Decision.Changes, patchV1(patch))
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode correction v1: %w", err)
	}
	const correctionLimit = 1 << 20
	if len(data) > correctionLimit {
		return nil, ErrCorrectionTooLarge
	}
	return data, nil
}

func (p *Postgres) DecisionTarget(ctx context.Context, tournament, id string) (Appeal, error) {
	var appeal Appeal
	err := p.pool.QueryRow(ctx, "SELECT "+appealColumns+" FROM app.appeals WHERE tournament_id=$1 AND id=$2", tournament, id).Scan(appealTargets(&appeal)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return Appeal{}, ErrNotFound
	}
	return appeal, err
}
