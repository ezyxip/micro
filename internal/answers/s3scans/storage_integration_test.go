//go:build integration

package s3scans

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ezyxip/micro/internal/answers"
)

func TestPrivateMultipartStorage(t *testing.T) {
	s, err := New(os.Getenv("TEST_SCAN_ENDPOINT"), os.Getenv("TEST_SCAN_BUCKET"), "us-east-1",
		os.Getenv("TEST_SCAN_ACCESS_KEY"), os.Getenv("TEST_SCAN_SECRET_KEY"))
	if err != nil {
		t.Fatal(err)
	}
	key := "test/" + rand.Text()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.Delete(ctx, key); err != nil {
			t.Error(err)
		}
	})
	data := strings.Repeat("x", int(answers.MaxScanSize))
	if n, err := s.Put(t.Context(), key, "application/pdf", strings.NewReader(data)); err != nil || n != int64(len(data)) {
		t.Fatalf("upload size=%d err=%v", n, err)
	}
	body, err := s.Open(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(body)
	if closeErr := body.Close(); closeErr != nil {
		t.Error(closeErr)
	}
	if err != nil || string(got) != data {
		t.Fatalf("unexpected download of %d bytes: %v", len(got), err)
	}

	failing := key + "-failed"
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.Delete(ctx, failing); err != nil {
			t.Error(err)
		}
	})
	broken := errors.New("source interrupted")
	source := io.MultiReader(strings.NewReader(data[:partSize]), errorReader{broken})
	if _, err := s.Put(t.Context(), failing, "application/pdf", source); !errors.Is(err, broken) {
		t.Fatalf("interrupted upload: %v", err)
	}
	if body, err := s.Open(t.Context(), failing); err == nil {
		if err := body.Close(); err != nil {
			t.Error(err)
		}
		t.Fatal("partial upload is visible")
	}
}

type errorReader struct{ err error }

func (r errorReader) Read([]byte) (int, error) { return 0, r.err }
