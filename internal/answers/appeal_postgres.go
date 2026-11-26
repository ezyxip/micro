package answers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

func (p *Postgres) ApplyAppeal(ctx context.Context, id string, cmd AppealCorrection, now time.Time) (string, error) {
	if err := cmd.normalize(id); err != nil {
		return "", err
	}
	data, err := json.Marshal(cmd)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(data)
	var checkID string
	err = pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('appeal:'||$1::text,0))`, id); err != nil {
			return err
		}
		var actualHash []byte
		err := tx.QueryRow(ctx, `SELECT v.id,c.fingerprint FROM app.appeal_corrections c
			JOIN app.check_versions v ON v.appeal_id=c.appeal_id WHERE c.appeal_id=$1`, id).Scan(&checkID, &actualHash)
		if err == nil {
			if !bytes.Equal(hash[:], actualHash) {
				return ErrIdempotencyConflict
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		var sheet AnswerSheet
		err = tx.QueryRow(ctx, "SELECT "+sheetColumns+` FROM app.answer_sheets s
			JOIN app.check_versions v ON v.answer_sheet_id=s.id
			WHERE s.tournament_id=$1 AND s.team_participation_id=$2 AND v.id=$3 FOR UPDATE OF s`,
			cmd.TournamentID, cmd.TeamParticipationID, cmd.ContestedVersionID).Scan(sheetTargets(&sheet)...)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}

		var contested, latest CheckVersion
		err = tx.QueryRow(ctx, "SELECT "+versionColumns+" FROM app.check_versions WHERE id=$1", cmd.ContestedVersionID).
			Scan(versionTargets(&contested)...)
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, "SELECT "+versionColumns+
			" FROM app.check_versions WHERE answer_sheet_id=$1 ORDER BY revision DESC LIMIT 1", sheet.ID).
			Scan(versionTargets(&latest)...)
		if err != nil {
			return err
		}
		findings, err := applyPatches(contested.Findings, latest.Findings, cmd.Decision.Changes)
		if err != nil {
			return err
		}
		version, err := CorrectCheck(sheet, &latest, CheckChange{
			ExpectedRevision: latest.Revision, Findings: findings, Reason: "решение апелляционной комиссии",
		}, cmd.Decision.ActorID, now)
		if err != nil {
			return err
		}
		version.AppealID = id
		if err := storeCheck(ctx, tx, sheet, version); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO app.appeal_corrections(appeal_id,fingerprint) VALUES($1,$2)", id, hash[:]); err != nil {
			return err
		}
		checkID = version.ID
		return nil
	})
	return checkID, err
}
