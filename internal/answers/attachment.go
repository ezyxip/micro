package answers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const MaxScanSize int64 = 20 << 20

// Allow an in-flight storage request to settle after a lost session.
const scanRecoveryGrace = 2 * time.Minute

var (
	ErrScanTooLarge        = errors.New("scan exceeds size limit")
	ErrAttachmentFinalized = errors.New("scan attachment already finalized")
	ErrScanUploadActive    = errors.New("scan upload or recovery is active")
	ErrScanTooRecent       = errors.New("scan reservation is younger than the recovery grace period")
)

type Attachment struct {
	ID          string    `json:"id"`
	SheetID     string    `json:"answerSheetId"`
	ContentType string    `json:"contentType"`
	Size        int64     `json:"sizeBytes"`
	ActorID     string    `json:"uploadedBy"`
	UploadedAt  time.Time `json:"uploadedAt"`
}

type ScanUploadStorage interface {
	Put(context.Context, string, string, io.Reader) (int64, error)
	Delete(context.Context, string) error
}

// UploadAttachment owns the session from reservation through finalization.
// finishInput verifies the rest of the upload protocol after storing the file.
func (p *Postgres) UploadAttachment(ctx context.Context, a Attachment, content io.Reader, objects ScanUploadStorage, finishInput func() error) (Attachment, error) {
	err := p.withScanLock(ctx, a.ID, func(conn *pgxpool.Conn) (err error) {
		err = conn.QueryRow(ctx, `INSERT INTO app.answer_sheet_attachments
            (id,answer_sheet_id,content_type,uploaded_by,uploaded_at)
            VALUES($1,$2,$3,$4,clock_timestamp()) RETURNING uploaded_at`, a.ID, a.SheetID, a.ContentType, a.ActorID).Scan(&a.UploadedAt)
		if err != nil {
			return fmt.Errorf("reserve scan: %w", err)
		}
		defer func() {
			if err == nil {
				return
			}
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_, cleanupErr := cleanScan(cleanup, conn, a.ID, objects.Delete)
			if cleanupErr != nil {
				slog.Warn("scan cleanup failed", "attachmentId", a.ID, "error", cleanupErr)
			}
			err = errors.Join(err, cleanupErr)
		}()
		a.Size, err = objects.Put(ctx, a.ID, a.ContentType, content)
		if err != nil {
			return err
		}
		if err = finishInput(); err != nil {
			return err
		}
		return finishAttachment(ctx, conn, a.ID, a.Size)
	})
	if err != nil {
		return Attachment{}, err
	}
	a.UploadedAt = a.UploadedAt.UTC()
	return a, nil
}

func finishAttachment(ctx context.Context, conn *pgxpool.Conn, id string, size int64) error {
	tag, err := conn.Exec(ctx, "UPDATE app.answer_sheet_attachments SET size_bytes=$2 WHERE id=$1 AND size_bytes IS NULL AND NOT cleanup_pending", id, size)
	if err != nil || tag.RowsAffected() == 1 {
		return err
	}
	var recordedSize *int64
	err = conn.QueryRow(ctx, "SELECT size_bytes FROM app.answer_sheet_attachments WHERE id=$1", id).Scan(&recordedSize)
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

// RecoverScan cleans a reservation marked for cleanup or older than the grace period.
// A confirmed or absent reservation returns false without touching object storage.
func (p *Postgres) RecoverScan(ctx context.Context, id string, deleteObject func(context.Context, string) error) (removed bool, err error) {
	if !ValidID(id) {
		return false, &ValidationError{Fields: []FieldError{{"attachmentId", "invalid"}}}
	}
	err = p.withScanLock(ctx, id, func(conn *pgxpool.Conn) error {
		var eligible bool
		err := conn.QueryRow(ctx, `SELECT cleanup_pending OR uploaded_at <= clock_timestamp()-$2::bigint*interval '1 second'
            FROM app.answer_sheet_attachments WHERE id=$1 AND size_bytes IS NULL`,
			id, int64(scanRecoveryGrace/time.Second)).Scan(&eligible)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read scan reservation: %w", err)
		}
		if !eligible {
			return ErrScanTooRecent
		}
		removed, err = cleanScan(ctx, conn, id, deleteObject)
		return err
	})
	return removed, err
}

func cleanScan(ctx context.Context, conn *pgxpool.Conn, id string, deleteObject func(context.Context, string) error) (bool, error) {
	tag, err := conn.Exec(ctx, "UPDATE app.answer_sheet_attachments SET cleanup_pending=true WHERE id=$1 AND size_bytes IS NULL", id)
	if err != nil {
		return false, fmt.Errorf("mark scan for cleanup: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	if err := deleteObject(ctx, id); err != nil {
		return false, fmt.Errorf("delete scan object: %w", err)
	}
	_, err = conn.Exec(ctx, "DELETE FROM app.answer_sheet_attachments WHERE id=$1 AND cleanup_pending AND size_bytes IS NULL", id)
	if err != nil {
		return false, fmt.Errorf("remove scan reservation: %w", err)
	}
	return true, nil
}

func (p *Postgres) withScanLock(ctx context.Context, id string, operation func(*pgxpool.Conn) error) error {
	conn, err := p.scanPool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("get scan database session: %w", err)
	}
	const key = "hashtextextended('answer-scan:'||$1::text,0)"
	var locked bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock("+key+")", id).Scan(&locked); err != nil {
		return errors.Join(fmt.Errorf("lock scan database session: %w", err), discardScanSession(ctx, conn))
	}
	if !locked {
		conn.Release()
		return ErrScanUploadActive
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		var unlocked bool
		unlockErr := conn.QueryRow(cleanup, "SELECT pg_advisory_unlock("+key+")", id).Scan(&unlocked)
		if unlockErr == nil && unlocked {
			conn.Release()
			return
		}
		// A session with an ambiguous lock must never return to the pool.
		slog.Warn("release scan database lock failed", "attachmentId", id, "unlocked", unlocked,
			"error", errors.Join(unlockErr, discardScanSession(ctx, conn)))
	}()
	return operation(conn)
}

func discardScanSession(ctx context.Context, conn *pgxpool.Conn) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	return conn.Hijack().Close(cleanup)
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
