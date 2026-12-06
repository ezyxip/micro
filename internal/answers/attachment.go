package answers

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

const MaxScanSize int64 = 20 << 20

var (
	ErrScanTooLarge        = errors.New("scan exceeds size limit")
	ErrAttachmentFinalized = errors.New("scan attachment already finalized")
)

type Attachment struct {
	ID          string    `json:"id"`
	SheetID     string    `json:"answerSheetId"`
	ContentType string    `json:"contentType"`
	Size        int64     `json:"sizeBytes"`
	ActorID     string    `json:"uploadedBy"`
	UploadedAt  time.Time `json:"uploadedAt"`
}

func (p *Postgres) ReserveAttachment(ctx context.Context, a Attachment) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO app.answer_sheet_attachments
		(id,answer_sheet_id,content_type,uploaded_by,uploaded_at) VALUES($1,$2,$3,$4,$5)`, a.ID, a.SheetID, a.ContentType, a.ActorID, a.UploadedAt)
	return err
}

func (p *Postgres) FinishAttachment(ctx context.Context, id string, size int64) error {
	tag, err := p.pool.Exec(ctx, "UPDATE app.answer_sheet_attachments SET size_bytes=$2 WHERE id=$1 AND size_bytes IS NULL AND NOT cleanup_pending", id, size)
	if err != nil || tag.RowsAffected() == 1 {
		return err
	}
	var recordedSize *int64
	err = p.pool.QueryRow(ctx, "SELECT size_bytes FROM app.answer_sheet_attachments WHERE id=$1", id).Scan(&recordedSize)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if recordedSize != nil && *recordedSize == size {
		return nil
	}
	return ErrAttachmentFinalized
}

// MarkAttachmentCleanup prevents finalization while an object is being cleaned up.
func (p *Postgres) MarkAttachmentCleanup(ctx context.Context, id string) (bool, error) {
	tag, err := p.pool.Exec(ctx, "UPDATE app.answer_sheet_attachments SET cleanup_pending=true WHERE id=$1 AND size_bytes IS NULL", id)
	return tag.RowsAffected() == 1, err
}

// CancelAttachment removes a cleanup reservation after deletion from storage.
func (p *Postgres) CancelAttachment(ctx context.Context, id string) (bool, error) {
	tag, err := p.pool.Exec(ctx, "DELETE FROM app.answer_sheet_attachments WHERE id=$1 AND cleanup_pending", id)
	return tag.RowsAffected() == 1, err
}

func (p *Postgres) Attachment(ctx context.Context, sheet, id string) (Attachment, error) {
	var a Attachment
	err := p.pool.QueryRow(ctx, `SELECT id,answer_sheet_id,content_type,size_bytes,uploaded_by,uploaded_at
		FROM app.answer_sheet_attachments WHERE answer_sheet_id=$1 AND id=$2 AND size_bytes IS NOT NULL`, sheet, id).
		Scan(&a.ID, &a.SheetID, &a.ContentType, &a.Size, &a.ActorID, &a.UploadedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Attachment{}, ErrNotFound
	}
	a.UploadedAt = a.UploadedAt.UTC()
	return a, err
}

func (p *Postgres) ListAttachments(ctx context.Context, sheet string) ([]Attachment, error) {
	rows, err := p.pool.Query(ctx, `SELECT id,answer_sheet_id,content_type,size_bytes,uploaded_by,uploaded_at
        FROM app.answer_sheet_attachments WHERE answer_sheet_id=$1 AND size_bytes IS NOT NULL ORDER BY uploaded_at,id`, sheet)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows([]Attachment{}, rows, func(row pgx.CollectableRow) (Attachment, error) {
		var a Attachment
		err := row.Scan(&a.ID, &a.SheetID, &a.ContentType, &a.Size, &a.ActorID, &a.UploadedAt)
		a.UploadedAt = a.UploadedAt.UTC()
		return a, err
	})
}
