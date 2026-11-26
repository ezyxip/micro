package appeals

import (
	"bytes"
	"context"
	"errors"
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

func (p *Postgres) Submit(ctx context.Context, candidate Appeal, key string, hash [32]byte,
	resolve func(context.Context) (string, error)) (Appeal, bool, error) {
	result, replay := candidate, false
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(json_build_array($1::text,$2::text)::text,0))`,
			candidate.TournamentID, key); err != nil {
			return err
		}
		var priorHash []byte
		err := tx.QueryRow(ctx, "SELECT "+appealColumns+",fingerprint FROM app.appeals WHERE tournament_id=$1 AND idempotency_key=$2",
			candidate.TournamentID, key).Scan(append(appealTargets(&result), &priorHash)...)
		if err == nil {
			if !bytes.Equal(hash[:], priorHash) {
				return ErrIdempotency
			}
			result.SubmittedAt = result.SubmittedAt.UTC()
			replay = true
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var exists bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM app.appeals
			WHERE tournament_id=$1 AND team_participation_id=$2 AND contested_version_id=$3)`,
			candidate.TournamentID, candidate.TeamParticipationID, candidate.ContestedVersionID).Scan(&exists)
		if err != nil {
			return err
		}
		if exists {
			return ErrDuplicate
		}
		game, err := resolve(ctx)
		if err != nil {
			return err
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
		return err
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
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE app.appeals SET status=$2 WHERE id=$1", id, input.Status); err != nil {
			return err
		}
		if input.Status == Upheld {
			// The delivery key is the outbox primary key. The body follows ADR 0006.
			payload := struct {
				Scope
				ContestedVersionID string   `json:"contestedCheckVersionId"`
				Decision           Decision `json:"decision"`
			}{current.Scope, current.ContestedVersionID, decision}
			payload.Decision.Reason = ""
			if _, err := tx.Exec(ctx, `INSERT INTO app.correction_outbox(appeal_id,payload,available_at)
				VALUES($1,$2,$3)`, id, payload, decision.DecidedAt); err != nil {
				return err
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
