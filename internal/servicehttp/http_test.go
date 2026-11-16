package servicehttp

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealth(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", Health)
	for _, tc := range []struct {
		name, method, path, body string
		status                   int
	}{
		{"health", http.MethodGet, "/healthz", "ok\n", http.StatusOK},
		{"unknown", http.MethodGet, "/missing", "404 page not found\n", http.StatusNotFound},
		{"method", http.MethodPost, "/healthz", "Method Not Allowed\n", http.StatusMethodNotAllowed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRecorder()
			mux.ServeHTTP(r, httptest.NewRequest(tc.method, tc.path, nil))
			if r.Code != tc.status || r.Body.String() != tc.body {
				t.Fatalf("got status %d body %q", r.Code, r.Body.String())
			}
		})
	}
}
