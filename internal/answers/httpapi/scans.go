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
	"github.com/ezyxip/micro/internal/answers/s3scans"
)

type Attachments interface {
	ReserveAttachment(context.Context, answers.Attachment) error
	FinishAttachment(context.Context, string, int64) error
	CancelAttachment(context.Context, string) (bool, error)
	Attachment(context.Context, string, string) (answers.Attachment, error)
}

type ScanObjects interface {
	Put(context.Context, string, string, io.Reader) (int64, error)
	Open(context.Context, string) (io.ReadCloser, error)
	Delete(context.Context, string) error
}

func (api API) registerScans(mux *http.ServeMux) {
	mux.HandleFunc("POST "+sheetPath+"/attachments", api.uploadScan)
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
	if _, err := api.Reviews.Sheet(ctx, scope, sheet); err != nil {
		fail(w, err)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, s3scans.MaxSize+(1<<20))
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
	ready := false
	defer func() {
		if !ready {
			api.cleanupScan(ctx, a.ID)
		}
	}()
	if err := api.Attachments.ReserveAttachment(ctx, a); err != nil {
		fail(w, err)
		return
	}

	a.Size, err = api.ScanObjects.Put(ctx, a.ID, contentType, reader)
	if err != nil {
		if _, large := errors.AsType[*http.MaxBytesError](err); large || errors.Is(err, s3scans.ErrTooLarge) {
			problem(w, 413, "scan_too_large")
			return
		}
		fail(w, err)
		return
	}
	if _, err := parts.NextPart(); err != io.EOF {
		scanInputError(w, err)
		return
	}
	if err := api.Attachments.FinishAttachment(ctx, a.ID, a.Size); err != nil {
		fail(w, err)
		return
	}
	ready = true
	writeJSON(w, 201, a)
}

func (api API) cleanupScan(ctx context.Context, id string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	removed, err := api.Attachments.CancelAttachment(ctx, id)
	if err != nil {
		slog.Warn("pending scan cleanup deferred", "attachmentId", id)
		return
	}
	if removed {
		if err := api.ScanObjects.Delete(ctx, id); err != nil {
			slog.Warn("scan object cleanup deferred", "attachmentId", id)
		}
	}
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
	if _, err := api.Reviews.Sheet(ctx, scope, sheet); err != nil {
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
