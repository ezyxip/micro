package httpapi

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/ezyxip/micro/internal/answers"
)

type Attachments interface {
	ReserveAttachment(context.Context, answers.Attachment) error
	FinishAttachment(context.Context, string, int64) error
	CancelAttachment(context.Context, string) (bool, error)
	MarkAttachmentCleanup(context.Context, string) (bool, error)
	ListAttachments(context.Context, string) ([]answers.Attachment, error)
	Attachment(context.Context, string, string) (answers.Attachment, error)
}

type ScanObjects interface {
	Put(context.Context, string, string, io.Reader) (int64, error)
	Open(context.Context, string) (io.ReadCloser, error)
	Delete(context.Context, string) error
}

func (api API) registerScans(mux *http.ServeMux) {
	mux.HandleFunc("POST "+sheetPath+"/attachments", api.uploadScan)
	mux.HandleFunc("GET "+sheetPath+"/attachments", api.listScans)
	mux.HandleFunc("GET "+sheetPath+"/attachments/{attachment}", api.downloadScan)
}

func (api API) uploadScan(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	scope := requestScope(r)
	actor, ok := api.reviewActor(ctx, w, r, "scan:upload", scope)
	if !ok {
		return
	}
	if !api.scanReady(w) {
		return
	}
	sheet := r.PathValue("sheet")
	if _, err := api.Sheets.Sheet(ctx, scope, sheet); err != nil {
		fail(w, err)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, answers.MaxScanSize+(1<<20))
	parts, err := r.MultipartReader()
	if err != nil {
		problem(w, 400, "invalid_multipart")
		return
	}
	part, err := parts.NextPart()
	if err != nil {
		scanInputError(w, err)
		return
	}
	if part.FormName() != "scan" || part.FileName() == "" {
		problem(w, 400, "expected_scan")
		return
	}
	reader := bufio.NewReader(part)
	prefix, err := reader.Peek(512)
	if err != nil && err != io.EOF {
		scanInputError(w, err)
		return
	}
	contentType := http.DetectContentType(prefix)
	switch contentType {
	case "application/pdf", "image/jpeg", "image/png":
	default:
		problem(w, 415, "unsupported_scan_type")
		return
	}
	a := answers.Attachment{ID: rand.Text(), SheetID: sheet, ContentType: contentType, ActorID: actor, UploadedAt: api.Now().UTC().Truncate(time.Microsecond)}
	size, err := api.persistScan(ctx, a, reader, func() error {
		if _, err := parts.NextPart(); err != io.EOF {
			return errors.Join(errInvalidScanParts, err)
		}
		return nil
	})
	switch {
	case err == nil:
		a.Size = size
		writeJSON(w, http.StatusCreated, a)
	case errors.Is(err, answers.ErrScanTooLarge):
		problem(w, http.StatusRequestEntityTooLarge, "scan_too_large")
	case errors.Is(err, errInvalidScanParts):
		scanInputError(w, err)
	default:
		if _, large := errors.AsType[*http.MaxBytesError](err); large {
			problem(w, http.StatusRequestEntityTooLarge, "scan_too_large")
		} else {
			fail(w, err)
		}
	}
}

var errInvalidScanParts = errors.New("expected exactly one scan part")

func (api API) persistScan(ctx context.Context, a answers.Attachment, content io.Reader, finishInput func() error) (size int64, err error) {
	// Cleanup checks the reservation before deleting any ready or ambiguously committed object.
	defer func() {
		if err != nil {
			api.cleanupScan(ctx, a.ID)
		}
	}()
	if err := api.Attachments.ReserveAttachment(ctx, a); err != nil {
		return 0, err
	}
	size, err = api.ScanObjects.Put(ctx, a.ID, a.ContentType, content)
	if err != nil {
		return 0, err
	}
	if err := finishInput(); err != nil {
		return 0, err
	}
	return size, api.Attachments.FinishAttachment(ctx, a.ID, size)
}

func (api API) cleanupScan(ctx context.Context, id string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	marked, err := api.Attachments.MarkAttachmentCleanup(ctx, id)
	if err != nil {
		slog.Warn("pending scan cleanup deferred", "attachmentId", id)
		return
	}
	if !marked {
		return
	}
	if err := api.ScanObjects.Delete(ctx, id); err != nil {
		slog.Warn("scan object cleanup deferred", "attachmentId", id)
		return
	}
	if _, err := api.Attachments.CancelAttachment(ctx, id); err != nil {
		slog.Warn("scan reservation cleanup deferred", "attachmentId", id)
	}
}

func (api API) listScans(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	scope := requestScope(r)
	if _, ok := api.reviewActor(ctx, w, r, "scan:read", scope); !ok {
		return
	}
	if !api.scanReady(w) {
		return
	}
	sheet := r.PathValue("sheet")
	if _, err := api.Sheets.Sheet(ctx, scope, sheet); err != nil {
		fail(w, err)
		return
	}
	items, err := api.Attachments.ListAttachments(ctx, sheet)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Items []answers.Attachment `json:"items"`
	}{items})
}

func (api API) downloadScan(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	scope := requestScope(r)
	if _, ok := api.reviewActor(ctx, w, r, "scan:read", scope); !ok {
		return
	}
	if !api.scanReady(w) {
		return
	}
	sheet, id := r.PathValue("sheet"), r.PathValue("attachment")
	if !answers.ValidID(id) {
		problem(w, 400, "invalid_request")
		return
	}
	if _, err := api.Sheets.Sheet(ctx, scope, sheet); err != nil {
		fail(w, err)
		return
	}
	a, err := api.Attachments.Attachment(ctx, sheet, id)
	if err != nil {
		fail(w, err)
		return
	}
	body, err := api.ScanObjects.Open(ctx, id)
	if err != nil {
		fail(w, err)
		return
	}
	defer func() {
		if err := body.Close(); err != nil {
			slog.Warn("scan response stream close failed")
		}
	}()
	w.Header().Set("Content-Type", a.ContentType)
	w.Header().Set("Content-Length", strconv.FormatInt(a.Size, 10))
	w.Header().Set("Content-Disposition", "attachment")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	if _, err := io.CopyN(w, body, a.Size); err != nil {
		slog.Warn("scan download interrupted")
	}
}

func (api API) scanReady(w http.ResponseWriter) bool {
	if api.Attachments == nil || api.ScanObjects == nil {
		problem(w, 503, "scan_storage_unavailable")
		return false
	}
	return true
}

func scanInputError(w http.ResponseWriter, err error) {
	if _, large := errors.AsType[*http.MaxBytesError](err); large {
		problem(w, 413, "scan_too_large")
		return
	}
	problem(w, 400, "invalid_multipart")
}
