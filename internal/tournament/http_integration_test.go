//go:build integration

package tournament

import (
	"io"
	"net/http"
	"os"
	"testing"
	"time"
)

func TestContainerHealth(t *testing.T) {
	url := os.Getenv("TEST_API_URL")
	if url == "" {
		t.Fatal("TEST_API_URL is required; use make integration-test")
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(url + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := resp.Body.Close(); err != nil {
			t.Errorf("close response: %v", err)
		}
	})
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || string(body) != "ok\n" {
		t.Fatalf("got status %d body %q", resp.StatusCode, body)
	}
}
