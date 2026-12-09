package answers

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Postgres struct {
	pool, scanPool *pgxpool.Pool
}

func NewPostgres(pool *pgxpool.Pool) *Postgres {
	return NewPostgresWithScanPool(pool, pool)
}

func NewPostgresWithScanPool(pool, scanPool *pgxpool.Pool) *Postgres {
	return &Postgres{pool: pool, scanPool: scanPool}
}

const sheetColumns = "s.id, s.tournament_id, s.game_id, s.team_participation_id, s.answers, s.accepted_by, s.accepted_at"

func sheetTargets(sheet *AnswerSheet) []any {
	return []any{&sheet.ID, &sheet.TournamentID, &sheet.GameID, &sheet.TeamParticipationID,
		&sheet.Answers, &sheet.AcceptedBy, &sheet.AcceptedAt}
}

func (p *Postgres) Accept(ctx context.Context, sheet AnswerSheet, key string, fingerprint [32]byte, verify func(context.Context) error) (IntakeResult, error) {
	var result IntakeResult
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		// A concurrent request with the same tournament/key must read the first result.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(json_build_array($1::text,$2::text)::text,0))`,
			sheet.TournamentID, key); err != nil {
			return fmt.Errorf("lock intake key: %w", err)
		}
		var previous AnswerSheet
		var previousHash []byte
		err := tx.QueryRow(ctx, "SELECT "+sheetColumns+`, k.fingerprint
			FROM app.intake_keys k JOIN app.answer_sheets s ON s.id=k.answer_sheet_id
			WHERE k.tournament_id=$1 AND k.idempotency_key=$2`, sheet.TournamentID, key).
			Scan(append(sheetTargets(&previous), &previousHash)...)
		switch {
		case err == nil:
			if !bytes.Equal(fingerprint[:], previousHash) {
				return ErrIdempotencyConflict
			}
			previous.AcceptedAt = previous.AcceptedAt.UTC()
			result = IntakeResult{Sheet: previous, Replay: true}
			return nil
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("read intake key: %w", err)
		}
		if err := verify(ctx); err != nil {
			return err
		}
		if err := insertSheet(ctx, tx, sheet); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO app.intake_keys(tournament_id,idempotency_key,fingerprint,answer_sheet_id)
			VALUES($1,$2,$3,$4)`, sheet.TournamentID, key, fingerprint[:], sheet.ID); err != nil {
			return fmt.Errorf("record intake key: %w", err)
		}
		result = IntakeResult{Sheet: sheet}
		return nil
	})
	if err != nil {
		return IntakeResult{}, err
	}
	return result, nil
}

func insertSheet(ctx context.Context, tx pgx.Tx, sheet AnswerSheet) error {
	if _, err := tx.Exec(ctx, `INSERT INTO app.answer_sheets
		(id,tournament_id,game_id,team_participation_id,answers,accepted_by,accepted_at)
		VALUES($1,$2,$3,$4,$5,$6,$7)`, sheet.ID, sheet.TournamentID, sheet.GameID, sheet.TeamParticipationID,
		sheet.Answers, sheet.AcceptedBy, sheet.AcceptedAt); err != nil {
		return fmt.Errorf("insert answer sheet: %w", err)
	}
	taskCodes := make([]string, 0, len(sheet.Answers))
	for _, answer := range sheet.Answers {
		taskCodes = append(taskCodes, answer.TaskCode)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.submitted_tasks
		(tournament_id,game_id,team_participation_id,task_code,answer_sheet_id)
		SELECT $1,$2,$3,code,$4 FROM unnest($5::text[]) AS code ORDER BY code`,
		sheet.TournamentID, sheet.GameID, sheet.TeamParticipationID, sheet.ID, taskCodes); err != nil {
		if violation, ok := errors.AsType[*pgconn.PgError](err); ok &&
			violation.Code == "23505" && violation.ConstraintName == "submitted_tasks_unique" {
			return ErrTaskAlreadySubmitted
		}
		return fmt.Errorf("reserve submitted tasks: %w", err)
	}
	return nil
}
