//go:build integration

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ezyxip/micro/internal/answers"
	"github.com/ezyxip/micro/internal/answers/s3scans"
)

type scanGate struct{ testGate }

func (g scanGate) Authorize(ctx context.Context, token, action string, scope answers.GameScope) (string, error) {
	if token == "Bearer uploader" {
		if action == "scan:upload" && scope.TournamentID == g.tournament {
			return "operator", nil
		}
		return "", ErrForbidden
	}
	return g.testGate.Authorize(ctx, token, action, scope)
}

func TestScanHTTP(t *testing.T) {
	api, tournament := testAPI(t)
	pool, err := pgxpool.New(t.Context(), os.Getenv("TEST_ANSWERS_DSN"))
	if err != nil {
		t.Fatal("invalid test DB")
	}
	t.Cleanup(pool.Close)
	objects, err := s3scans.New(os.Getenv("TEST_SCAN_ENDPOINT"), os.Getenv("TEST_SCAN_BUCKET"), "us-east-1",
		os.Getenv("TEST_SCAN_ACCESS_KEY"), os.Getenv("TEST_SCAN_SECRET_KEY"))
	if err != nil {
		t.Fatal(err)
	}
	api.Attachments, api.ScanObjects, api.Gate = answers.NewPostgres(pool), objects, scanGate{testGate{tournament}}
	mux := http.NewServeMux()
	api.RegisterPublic(mux)
	game := "/v1/tournaments/" + tournament + "/games/game"
	body := `{"teamParticipationId":"team","answers":[{"taskCode":"q","value":"x"}]}`
	sheet := readBody[answers.AnswerSheet](t, call(t, mux, http.MethodPost, game+"/answer-sheets", body, "fixture", "key", 201))
	path := game + "/team-participations/team/answer-sheets/" + sheet.ID + "/attachments"
	upload := func(data []byte, want int) *httptest.ResponseRecorder {
		t.Helper()
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		part, err := writer.CreateFormFile("scan", "sheet.pdf")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, path, &body)
		req.Header.Set("Authorization", "Bearer uploader")
		req.Header.Set("Content-Type", writer.FormDataContentType())
		result := httptest.NewRecorder()
		mux.ServeHTTP(result, req)
		if result.Code != want {
			t.Fatalf("upload got %d want %d: %s", result.Code, want, result.Body)
		}
		return result
	}
	upload([]byte("plain text disguised as PDF"), 415)
	large := make([]byte, answers.MaxScanSize+1)
	copy(large, "%PDF-1.4")
	upload(large, 413)
	data := []byte("%PDF-1.4\nfixture\n%%EOF")
	result := upload(data, 201)
	var a answers.Attachment
	if err := json.Unmarshal(result.Body.Bytes(), &a); err != nil || a.ID == "" {
		t.Fatalf("upload metadata %s: %v", result.Body, err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := pool.Exec(ctx, "DELETE FROM app.answer_sheet_attachments WHERE answer_sheet_id=$1", sheet.ID); err != nil {
			t.Error(err)
		}
		if err := objects.Delete(ctx, a.ID); err != nil {
			t.Error(err)
		}
	})
	call(t, mux, http.MethodGet, path+"/"+a.ID, "", "uploader", "", 403)
	got := call(t, mux, http.MethodGet, path+"/"+a.ID, "", "fixture", "", 200)
	if !bytes.Equal(data, got.Body.Bytes()) || got.Header().Get("Content-Disposition") != "attachment" ||
		got.Header().Get("Content-Type") != "application/pdf" {
		t.Fatal("download bytes or security headers differ")
	}
	missingID := "cleanup-" + a.ID
	if _, err := pool.Exec(t.Context(), `INSERT INTO app.answer_sheet_attachments
        (id,answer_sheet_id,content_type,uploaded_by,uploaded_at)
        VALUES($1,$2,'application/pdf','operator',clock_timestamp()-interval '3 minutes')`, missingID, sheet.ID); err != nil {
		t.Fatal(err)
	}
	store := answers.NewPostgres(pool)
	deleteErr := errors.New("test object store unavailable")
	if _, err := store.RecoverScan(t.Context(), missingID, func(context.Context, string) error { return deleteErr }); !errors.Is(err, deleteErr) {
		t.Fatalf("temporary cleanup error: %v", err)
	}
	var pending bool
	if err := pool.QueryRow(t.Context(), "SELECT cleanup_pending FROM app.answer_sheet_attachments WHERE id=$1", missingID).Scan(&pending); err != nil || !pending {
		t.Fatalf("failed S3 delete must retain reservation: %t %v", pending, err)
	}
	if _, err := pool.Exec(t.Context(), "UPDATE app.answer_sheet_attachments SET uploaded_at=clock_timestamp() WHERE id=$1", missingID); err != nil {
		t.Fatal(err)
	}
	if removed, err := store.RecoverScan(t.Context(), missingID, objects.Delete); err != nil || !removed {
		t.Fatalf("retry cleanup: %t %v", removed, err)
	}

	var attachments int
	err = pool.QueryRow(t.Context(), "SELECT count(*) FROM app.answer_sheet_attachments WHERE answer_sheet_id=$1", sheet.ID).Scan(&attachments)
	if err != nil || attachments != 1 {
		t.Fatalf("expected one attachment, count=%d err=%v", attachments, err)
	}
}
