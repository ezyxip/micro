package access

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type AuditRecord struct {
	ActorID      string `json:"actorId"`
	ObjectType   string `json:"objectType"`
	ObjectID     string `json:"objectId"`
	Action       string `json:"action"`
	TargetUserID string `json:"targetUserId,omitempty"`
	Role         Role   `json:"role,omitempty"`
	Reason       string `json:"reason"`
	Result       string `json:"result"`
}

type AuditEntry struct {
	ID           int64     `json:"id"`
	OccurredAt   time.Time `json:"occurredAt"`
	TournamentID string    `json:"tournamentId"`
	AuditRecord
}

type auditWriter interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func insertAudit(ctx context.Context, db auditWriter, tournamentID string, record AuditRecord) error {
	_, err := db.Exec(ctx, `
		INSERT INTO app.technical_audit (actor_id,tournament_id,object_type,object_id,action,target_user_id,role,reason,result)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		record.ActorID, tournamentID, record.ObjectType, record.ObjectID, record.Action, record.TargetUserID, string(record.Role), record.Reason, record.Result)
	return err
}

func (p *Postgres) RecordDenied(ctx context.Context, tournamentID string, record AuditRecord) error {
	record.Result = "denied"
	return insertAudit(ctx, p.pool, tournamentID, record)
}

func (p *Postgres) UpdateAudited(ctx context.Context, tournamentID string, record AuditRecord, mutate func(*Tournament) error) error {
	record.Result = "success"
	return p.update(ctx, tournamentID, mutate, &record)
}

func (p *Postgres) Audit(ctx context.Context, tournamentID string, beforeID int64, limit int) ([]AuditEntry, error) {
	if !validID(tournamentID) || beforeID < 0 || limit < 1 || limit > 100 {
		return nil, ErrInvalidInput
	}
	rows, err := p.pool.Query(ctx, `
		SELECT id,occurred_at,tournament_id,actor_id,object_type,object_id,action,target_user_id,role,reason,result
		FROM app.technical_audit WHERE tournament_id=$1 AND ($2::bigint=0 OR id<$2)
		ORDER BY id DESC LIMIT $3`, tournamentID, beforeID, limit)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows(make([]AuditEntry, 0, limit), rows, func(row pgx.CollectableRow) (AuditEntry, error) {
		var entry AuditEntry
		err := row.Scan(&entry.ID, &entry.OccurredAt, &entry.TournamentID, &entry.ActorID,
			&entry.ObjectType, &entry.ObjectID, &entry.Action, &entry.TargetUserID, &entry.Role, &entry.Reason, &entry.Result)
		entry.OccurredAt = entry.OccurredAt.UTC()
		return entry, err
	})
}
