package answers

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ezyxip/micro/internal/checkref"
)

type CheckCommand struct {
	GameScope
	SheetID string
	CheckChange
	ActorID string
	Now     time.Time
}

func (p *Postgres) Record(ctx context.Context, cmd CheckCommand) (CheckVersion, error) {
	return p.writeCheck(ctx, cmd, RecordCheck)
}

func (p *Postgres) Correct(ctx context.Context, cmd CheckCommand) (CheckVersion, error) {
	return p.writeCheck(ctx, cmd, CorrectCheck)
}

const sheetByScope = `SELECT ` + sheetColumns + ` FROM app.answer_sheets s
	WHERE s.tournament_id=$1 AND s.game_id=$2 AND s.team_participation_id=$3 AND s.id=$4`

const versionColumns = "id,answer_sheet_id,revision,coalesce(previous_version_id,''),findings,author_id,reason,recorded_at,coalesce(appeal_id,'')"

func versionTargets(version *CheckVersion) []any {
	return []any{&version.ID, &version.AnswerSheetID, &version.Revision, &version.PreviousVersionID,
		&version.Findings, &version.AuthorID, &version.Reason, &version.RecordedAt, &version.AppealID}
}

func (p *Postgres) writeCheck(ctx context.Context, cmd CheckCommand,
	build func(AnswerSheet, *CheckVersion, CheckChange, string, time.Time) (CheckVersion, error),
) (CheckVersion, error) {
	var version CheckVersion
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		var sheet AnswerSheet
		err := tx.QueryRow(ctx, sheetByScope+" FOR UPDATE", cmd.TournamentID, cmd.GameID, cmd.TeamParticipationID, cmd.SheetID).
			Scan(sheetTargets(&sheet)...)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("lock sheet for review: %w", err)
		}

		// READ COMMITTED gives this query a fresh snapshot after acquiring the sheet lock.
		prior := new(CheckVersion)
		err = tx.QueryRow(ctx, "SELECT "+versionColumns+` FROM app.check_versions
			WHERE answer_sheet_id=$1 ORDER BY revision DESC LIMIT 1`, sheet.ID).Scan(versionTargets(prior)...)
		if errors.Is(err, pgx.ErrNoRows) {
			prior = nil
		} else if err != nil {
			return fmt.Errorf("read latest check: %w", err)
		}
		version, err = build(sheet, prior, cmd.CheckChange, cmd.ActorID, cmd.Now)
		if err != nil {
			return err
		}
		return storeCheck(ctx, tx, sheet, version)
	})
	if err != nil {
		return CheckVersion{}, err
	}
	return version, nil
}

type checkEvent struct {
	EventID             string    `json:"eventId"`
	Type                string    `json:"type"`
	SchemaVersion       int       `json:"schemaVersion"`
	OccurredAt          time.Time `json:"occurredAt"`
	TournamentID        string    `json:"tournamentId"`
	GameID              string    `json:"gameId"`
	TeamParticipationID string    `json:"teamParticipationId"`
	SheetID             string    `json:"answerSheetId"`
	CheckVersionID      string    `json:"checkVersionId"`
	AppealID            string    `json:"appealId,omitempty"`
	Version             int64     `json:"version"`
}

func storeCheck(ctx context.Context, tx pgx.Tx, sheet AnswerSheet, version CheckVersion) error {
	ref := checkref.Response{
		TournamentID: sheet.TournamentID, GameID: sheet.GameID, TeamParticipationID: sheet.TeamParticipationID,
		SheetID: sheet.ID, ID: version.ID, TaskCodes: make([]string, 0, len(version.Findings)),
	}
	for _, finding := range version.Findings {
		ref.TaskCodes = append(ref.TaskCodes, finding.TaskCode)
	}
	if _, err := ref.Encode(); err != nil {
		return fmt.Errorf("validate check lookup response: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.check_versions
		(id,answer_sheet_id,revision,previous_version_id,findings,author_id,reason,recorded_at,appeal_id)
		VALUES($1,$2,$3,nullif($4,''),$5,$6,$7,$8,nullif($9,''))`, version.ID, sheet.ID, version.Revision,
		version.PreviousVersionID, version.Findings, version.AuthorID, version.Reason, version.RecordedAt, version.AppealID); err != nil {
		return fmt.Errorf("insert check version: %w", err)
	}
	event := checkEvent{
		EventID: rand.Text(), Type: "check.version_recorded", SchemaVersion: 1, OccurredAt: version.RecordedAt,
		TournamentID: sheet.TournamentID, GameID: sheet.GameID, TeamParticipationID: sheet.TeamParticipationID,
		SheetID: sheet.ID, CheckVersionID: version.ID, Version: version.Revision, AppealID: version.AppealID,
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.check_outbox (event_id,check_version_id,payload,occurred_at)
		VALUES($1,$2,$3,$4)`, event.EventID, version.ID, event, event.OccurredAt); err != nil {
		return fmt.Errorf("record check outbox: %w", err)
	}
	return nil
}
