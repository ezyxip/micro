//go:build integration

package integration

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/minio/minio-go/v7"

	"github.com/ezyxip/micro/internal/answers/s3scans"
)

func (s *stack) checkScanRecovery(sheet, readyID string, objects *s3scans.Storage) {
	t := s.t
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	relative := strings.TrimPrefix(sheet, s.answers)
	compose := func(args ...string) string {
		output, err := s.compose(ctx, args...)
		if err != nil {
			t.Fatalf("Compose %v: %v: %s", args, err, output)
		}
		return string(output)
	}
	orphan := s.holdScan(ctx, sheet, objects)
	if output, err := s.compose(ctx, "run", "--rm", "--no-deps", "answers", "recover-scan", orphan); err == nil || !strings.Contains(string(output), "scan upload or recovery is active") {
		t.Fatalf("recovery of active upload: %v: %s", err, output)
	}
	compose("kill", "-s", "SIGKILL", "answers")
	compose("up", "-d", "--wait", "--no-deps", "answers")
	s.answers = "http://" + strings.TrimSpace(compose("port", "answers", "8080"))
	if output, err := s.compose(ctx, "run", "--rm", "--no-deps", "answers", "recover-scan", orphan); err == nil || !strings.Contains(string(output), "recovery grace period") {
		t.Fatalf("recovery of recent reservation: %v: %s", err, output)
	}
	if _, err := s.db["answers"].Exec(ctx, `UPDATE app.answer_sheet_attachments
        SET uploaded_at=clock_timestamp()-interval '3 minutes' WHERE id=$1`, orphan); err != nil {
		t.Fatal(err)
	}
	compose("run", "--rm", "--no-deps", "answers", "recover-scan", orphan)
	var remaining int
	if err := s.db["answers"].QueryRow(ctx, "SELECT count(*) FROM app.answer_sheet_attachments WHERE id=$1", orphan).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("remaining scan reservations: %d, %v", remaining, err)
	}
	if body, err := objects.Open(ctx, orphan); err == nil {
		t.Fatalf("interrupted upload still exists in S3, close: %v", body.Close())
	} else if minio.ToErrorResponse(err).Code != "NoSuchKey" {
		t.Fatalf("read removed scan: %v", err)
	}

	compose("run", "--rm", "--no-deps", "answers", "recover-scan", orphan) // Idempotent.
	compose("run", "--rm", "--no-deps", "answers", "recover-scan", readyID)
	s.json(http.MethodGet, s.answers+relative+"/attachments/"+readyID, s.leader, "", "", 200)
}

// Omitting the final CRLF lets answers finish the S3 object while waiting for
// the end of the multipart body before it can commit the metadata.
func (s *stack) holdScan(ctx context.Context, sheet string, objects *s3scans.Storage) string {
	t := s.t
	t.Helper()
	var fixture bytes.Buffer
	form := multipart.NewWriter(&fixture)
	part, err := form.CreateFormFile("scan", "interrupted.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(part, "%PDF-1.4\ninterrupted integration upload\n%%EOF"); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}

	stream, writer := io.Pipe()
	t.Cleanup(func() { _ = writer.Close() })
	body := io.MultiReader(bytes.NewReader(bytes.TrimSuffix(fixture.Bytes(), []byte("\r\n"))), stream)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, sheet+"/attachments", body)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+s.operator)
	request.Header.Set("Content-Type", form.FormDataContentType())
	go func() {
		if response, err := http.DefaultClient.Do(request); err == nil {
			_ = response.Body.Close()
		}
	}()

	poll, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for {
		var id string
		err := s.db["answers"].QueryRow(poll, `SELECT id FROM app.answer_sheet_attachments
            WHERE answer_sheet_id=$1 AND size_bytes IS NULL`, path.Base(sheet)).Scan(&id)
		switch {
		case err == nil:
			object, err := objects.Open(poll, id)
			if err == nil {
				_ = object.Close()
				return id
			}
			if minio.ToErrorResponse(err).Code != "NoSuchKey" {
				t.Fatalf("wait for uploaded scan: %v", err)
			}
		case !errors.Is(err, pgx.ErrNoRows):
			t.Fatal(err)
		}
		select {
		case <-poll.Done():
			t.Fatal("scan object did not become visible while the reservation was pending")
		case <-time.After(50 * time.Millisecond):
		}
	}
}
