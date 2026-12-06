package appeals

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRetryDelayBound(t *testing.T) {
	for failures, minimum := range []int{1, 2, 4, 8, 16, 32, 60, 60, 60, 60} {
		if got := retryDelay(failures); got < minimum || got > min(60, minimum+minimum/4) {
			t.Fatalf("retry %d outside jitter bounds: %d", failures, got)
		}
	}
}

func TestDeliveryResponseClassification(t *testing.T) {
	for _, entry := range []struct {
		status           int
		body             string
		delivered, retry bool
	}{
		{200, `{"appealId":"test","checkVersionId":"v2"}`, true, false},
		{200, `{"appealId":"different","checkVersionId":"v2"}`, false, true},
		{200, `{"appealId":"test","checkVersionId":"v2"}{}`, false, true},
		{429, "", false, true},
		{503, "", false, true},
		{409, "", false, false},
	} {
		t.Run(fmt.Sprintf("%d/%s", entry.status, entry.body), func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(entry.status)
				if _, err := fmt.Fprint(w, entry.body); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			worker, err := NewWorker(nil, server.Client(), server.URL)
			if err != nil {
				t.Fatal(err)
			}
			result := worker.send(t.Context(), delivery{id: "test", body: []byte("{}")})
			if result.delivered != entry.delivered || result.retry != entry.retry {
				t.Fatalf("unexpected outcome success=%t retry=%t", result.delivered, result.retry)
			}
		})
	}
}
