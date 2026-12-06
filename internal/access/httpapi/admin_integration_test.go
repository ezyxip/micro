//go:build integration

package httpapi

import (
	"context"
	"net/http"
	"testing"

	"github.com/ezyxip/micro/internal/access"
	"github.com/ezyxip/micro/internal/access/identity"
)

type testIdentity struct{}

func (testIdentity) Subject(_ context.Context, bearer string) (string, error) {
	switch bearer {
	case "Bearer admin":
		return "admin", nil
	case "Bearer other":
		return "other", nil
	default:
		return "", identity.ErrInvalid
	}
}

func expectStatus(t *testing.T, handler http.Handler, method, path, body, bearer, service string, status int) {
	t.Helper()
	rec := request(handler, method, path, body, bearer, service)
	if rec.Code != status {
		t.Fatalf("%s %s: status=%d want=%d body=%s", method, path, rec.Code, status, rec.Body)
	}
}

func TestAdminAPI(t *testing.T) {
	repository, id := database(t)
	api := New(repository, testIdentity{})
	public, internal := http.NewServeMux(), http.NewServeMux()
	api.RegisterInternal(internal)
	api.RegisterPublic(public)
	prefix := "/v1/tournaments/" + id
	internalPath := "/internal/v1/tournaments/" + id + "/administrators/admin"
	expectStatus(t, internal, http.MethodPut, internalPath, "", "", "answers", 403)
	expectStatus(t, internal, http.MethodPut, internalPath, "", "", "appeals", 403)
	expectStatus(t, internal, http.MethodPut, internalPath, "", "", "access-bootstrap", 204)
	expectStatus(t, internal, http.MethodPost, "/internal/v1/authorize", "{}", "", "access-bootstrap", 403)
	expectStatus(t, public, http.MethodPut, internalPath, "", "admin", "", 404)
	rolePath := prefix + "/committee/member/roles/judge"
	expectStatus(t, public, http.MethodPut, rolePath, "", "", "", 401)
	expectStatus(t, public, http.MethodPut, rolePath, "", "other", "", 403)
	expectStatus(t, public, http.MethodPut, "/v1/tournaments/foreign/committee/member/roles/judge", "", "admin", "", 403)
	expectStatus(t, public, http.MethodPut, rolePath, "", "admin", "", 204)
	expectStatus(t, public, http.MethodDelete, prefix+"/committee/admin", "", "admin", "", 409)
	expectStatus(t, public, http.MethodPut, prefix+"/team-participations/team/leader", `{"userId":"leader"}`, "admin", "", 204)
	stored, err := repository.Read(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if !stored.Authorize("member", access.CreateCheck, access.Scope{TournamentID: id}) ||
		!stored.Authorize("leader", access.ReadScan, access.Scope{TournamentID: id, TeamParticipationID: "team"}) {
		t.Fatal("expected persisted role and leadership")
	}
	expectStatus(t, public, http.MethodDelete, prefix+"/team-participations/team/leader/leader", "", "admin", "", 204)
	expectStatus(t, public, http.MethodDelete, prefix+"/committee/member", "", "admin", "", 204)
}
