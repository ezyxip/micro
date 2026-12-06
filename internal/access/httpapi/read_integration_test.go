//go:build integration

package httpapi

import (
	"net/http"
	"strings"
	"testing"
)

func TestReadAPIReflectsChanges(t *testing.T) {
	repository, id := database(t)
	api := New(repository, testIdentity{})
	public, internal := http.NewServeMux(), http.NewServeMux()
	api.RegisterPublic(public)
	api.RegisterInternal(internal)
	prefix := "/v1/tournaments/" + id
	expectStatus(t, internal, http.MethodPut, "/internal/v1/tournaments/"+id+"/administrators/admin", "", "", "access-bootstrap", 204)
	check := func(path, bearer string, expected ...string) {
		t.Helper()
		rec := request(public, http.MethodGet, prefix+path, "", bearer, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
		}
		for _, part := range expected {
			if !strings.Contains(rec.Body.String(), part) {
				t.Fatalf("expected %q in %s", part, rec.Body)
			}
		}
	}
	check("/me", "other", `"roles":[]`, `"actions":[]`)
	check("/committee", "", `"userId":"admin"`)
	role := prefix + "/committee/other/roles/judge"
	expectStatus(t, public, http.MethodPut, role, "", "admin", "", 204)
	check("/me", "other", `"roles":["judge"]`, `"check:create"`)
	check("/me/actions", "other", `"check:create"`)
	check("/committee", "", `"userId":"other","roles":["judge"]`)
	expectStatus(t, public, http.MethodDelete, role, "", "admin", "", 204)
	check("/me", "other", `"roles":[]`, `"actions":[]`)
	expectStatus(t, public, http.MethodGet, prefix+"/me", "", "", "", 401)
}
