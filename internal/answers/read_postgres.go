package answers

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

type QueueItem struct {
	GameScope
	SheetID    string    `json:"answerSheetId"`
	AcceptedAt time.Time `json:"acceptedAt"`
}

// Queue returns an empty page for a missing cursor or one outside the requested game.
func (p *Postgres) Queue(ctx context.Context, tournamentID, gameID, after string) ([]QueueItem, error) {
	rows, err := p.pool.Query(ctx, `SELECT s.tournament_id,s.game_id,s.team_participation_id,s.id,s.accepted_at
		FROM app.answer_sheets s WHERE s.tournament_id=$1 AND s.game_id=$2
		AND NOT EXISTS (SELECT FROM app.check_versions v WHERE v.answer_sheet_id=s.id)
		AND ($3='' OR (s.accepted_at,s.id) >
			(SELECT accepted_at,id FROM app.answer_sheets WHERE tournament_id=$1 AND game_id=$2 AND id=$3))
		ORDER BY s.accepted_at,s.id LIMIT 50`, tournamentID, gameID, after)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows(make([]QueueItem, 0), rows, func(row pgx.CollectableRow) (QueueItem, error) {
		var item QueueItem
		err := row.Scan(&item.TournamentID, &item.GameID, &item.TeamParticipationID, &item.SheetID, &item.AcceptedAt)
		item.AcceptedAt = item.AcceptedAt.UTC()
		return item, err
	})
}

func (p *Postgres) Sheet(ctx context.Context, scope GameScope, sheetID string) (AnswerSheet, error) {
	var sheet AnswerSheet
	err := p.pool.QueryRow(ctx, sheetByScope, scope.TournamentID, scope.GameID, scope.TeamParticipationID, sheetID).
		Scan(sheetTargets(&sheet)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return AnswerSheet{}, ErrNotFound
	}
	sheet.AcceptedAt = sheet.AcceptedAt.UTC()
	return sheet, err
}

func (p *Postgres) History(ctx context.Context, scope GameScope, sheetID string, before int64) ([]CheckVersion, error) {
	if _, err := p.Sheet(ctx, scope, sheetID); err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, "SELECT "+versionColumns+` FROM app.check_versions
		WHERE answer_sheet_id=$1 AND ($2::bigint=0 OR revision<$2) ORDER BY revision DESC LIMIT 50`, sheetID, before)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows(make([]CheckVersion, 0), rows, func(row pgx.CollectableRow) (CheckVersion, error) {
		var version CheckVersion
		err := row.Scan(versionTargets(&version)...)
		version.RecordedAt = version.RecordedAt.UTC()
		return version, err
	})
}

type CheckRef struct {
	GameScope
	SheetID   string   `json:"answerSheetId"`
	ID        string   `json:"checkVersionId"`
	TaskCodes []string `json:"taskCodes"`
}

func (p *Postgres) CheckReference(ctx context.Context, tournamentID, participationID, versionID string) (CheckRef, error) {
	var ref CheckRef
	err := p.pool.QueryRow(ctx, `SELECT s.tournament_id,s.game_id,s.team_participation_id,s.id,v.id,
        ARRAY(SELECT item->>'taskCode' FROM jsonb_array_elements(v.findings) item)
		FROM app.check_versions v JOIN app.answer_sheets s ON s.id=v.answer_sheet_id
		WHERE s.tournament_id=$1 AND s.team_participation_id=$2 AND v.id=$3`,
		tournamentID, participationID, versionID).
		Scan(&ref.TournamentID, &ref.GameID, &ref.TeamParticipationID, &ref.SheetID, &ref.ID, &ref.TaskCodes)
	if errors.Is(err, pgx.ErrNoRows) {
		return CheckRef{}, ErrNotFound
	}
	return ref, err
}
