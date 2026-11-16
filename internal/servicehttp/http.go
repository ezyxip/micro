package servicehttp

import (
	"io"
	"net/http"
)

// Health reports process liveness, not dependency readiness.
func Health(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, "ok\n")
}
