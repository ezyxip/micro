//go:build integration

package integration

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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
	orphan, _ := s.holdScan(ctx, sheet, "", objects)
	relative := strings.TrimPrefix(sheet, s.answers)
	compose := func(args ...string) string {
		t.Helper()
		output, err := s.compose(ctx, args...)
		if err != nil {
			t.Fatalf("Compose %v: %v: %s", args, err, output)
		}
		return string(output)
	}
	compose("kill", "-s", "SIGKILL", "answers")
	compose("up", "-d", "--wait", "--no-deps", "answers")
	s.answers = "http://" + strings.TrimSpace(compose("port", "answers", "8080"))
	sheet = s.answers + relative

	if output, err := s.compose(ctx, "run", "--rm", "--no-deps", "answers", "recover-scan", orphan); err == nil || !strings.Contains(string(output), "recovery grace period") {
		t.Fatalf("recovery of recent reservation: %v: %s", err, output)
	}
	// Advance only this fixture's timestamp instead of waiting two minutes.
	if _, err := s.db["answers"].Exec(ctx, `UPDATE app.answer_sheet_attachments
        SET uploaded_at=clock_timestamp()-interval '3 minutes' WHERE id=$1`, orphan); err != nil {
		t.Fatal(err)
	}
	active, finish := s.holdScan(ctx, sheet, orphan, objects)
	if output, err := s.compose(ctx, "run", "--rm", "--no-deps", "answers", "recover-scan", active); err == nil || !strings.Contains(string(output), "scan upload or recovery is active") {
		t.Fatalf("recovery of active upload: %v: %s", err, output)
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
	finish()
	for _, id := range []string{readyID, active} {
		s.json(http.MethodGet, sheet+"/attachments/"+id, s.leader, "", "", 200)
	}
}

// Omitting the final CRLF lets answers finish the S3 object while waiting for
// the end of the multipart body before it can commit the metadata.
func (s *stack) holdScan(ctx context.Context, sheet, exclude string, objects *s3scans.Storage) (string, func()) {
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

	reqCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	stream, writer := io.Pipe()
	request, err := http.NewRequestWithContext(reqCtx, http.MethodPost, sheet+"/attachments", stream)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan struct{})
	var uploadErr error
	t.Cleanup(func() {
		cancel()
		if err := writer.Close(); err != nil {
			t.Error(err)
		}
		<-done
	})
	request.Header.Set("Authorization", "Bearer "+s.operator)
	request.Header.Set("Content-Type", form.FormDataContentType())
	go func() {
		defer close(done)
		response, err := http.DefaultClient.Do(request)
		uploadErr = err
		if err == nil {
			uploadErr = response.Body.Close()
			if response.StatusCode != http.StatusCreated {
				uploadErr = errors.Join(uploadErr, fmt.Errorf("upload status %d", response.StatusCode))
			}
		}
	}()
	if _, err := writer.Write(bytes.TrimSuffix(fixture.Bytes(), []byte("\r\n"))); err != nil {
		t.Fatal(err)
	}

	poll, pollCancel := context.WithTimeout(ctx, 10*time.Second)
	defer pollCancel()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	var id string
	for {
		if id == "" {
			err := s.db["answers"].QueryRow(poll, `SELECT id FROM app.answer_sheet_attachments
                WHERE answer_sheet_id=$1 AND id<>$2 AND size_bytes IS NULL`, path.Base(sheet), exclude).Scan(&id)
			if err == nil {
				t.Cleanup(func() {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					if err := objects.Delete(ctx, id); err != nil {
						t.Error(err)
					}
				})
			} else if !errors.Is(err, pgx.ErrNoRows) {
				t.Fatal(err)
			}
		}
		if id != "" {
			body, err := objects.Open(poll, id)
			if err == nil {
				if err := body.Close(); err != nil {
					t.Fatal(err)
				}
				break
			}
			if minio.ToErrorResponse(err).Code != "NoSuchKey" {
				t.Fatalf("wait for uploaded scan: %v", err)
			}
		}
		select {
		case <-done:
			t.Fatalf("upload finished before the final boundary: %v", uploadErr)
		case <-poll.Done():
			t.Fatal("scan object did not become visible while the reservation was pending")
		case <-tick.C:
		}
	}
	return id, func() {
		t.Helper()
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		<-done // The upload request has its own deadline.
		if uploadErr != nil {
			t.Fatal(uploadErr)
		}
	}
}
