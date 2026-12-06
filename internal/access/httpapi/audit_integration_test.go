//go:build integration

package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/ezyxip/micro/internal/access"
)

func TestTechnicalAudit(t *testing.T) {
	repository, id := database(t)
	api := New(repository, testIdentity{})
	public, private := http.NewServeMux(), http.NewServeMux()
	api.RegisterPublic(public)
	api.RegisterInternal(private)
	prefix := "/v1/tournaments/" + id
	expectStatus(t, private, http.MethodPut, "/internal/v1/tournaments/"+id+"/administrators/admin", "", "", "access-bootstrap", 204)
	expectStatus(t, public, http.MethodPut, prefix+"/committee/member/roles/judge", "", "admin", "", 204)
	expectStatus(t, public, http.MethodPut, prefix+"/committee/member/roles/judge", "", "admin", "", 204)
	denied := `{"subject":"other","action":"scan:read","tournamentId":"` + id + `","resource":{"kind":"tournament"}}`
	expectStatus(t, private, http.MethodPost, "/internal/v1/authorize", denied, "", "answers", 200)
	expectStatus(t, public, http.MethodGet, prefix+"/audit", "", "other", "", 403)
	response := request(public, http.MethodGet, prefix+"/audit", "", "admin", "")
	var result struct{ Entries []access.AuditEntry }
	if response.Code != 200 {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 4 {
		t.Fatalf("expected four entries, got %+v", result.Entries)
	}
	latest, repeated, grant := result.Entries[0], result.Entries[1], result.Entries[2]
	if repeated.Result != "no_change" || repeated.ActorID != "admin" || repeated.Role != access.Judge {
		t.Fatalf("unexpected repeated grant: %+v", repeated)
	}
	if latest.TournamentID != id || latest.ActorID != "other" || latest.Result != "denied" ||
		latest.Action != "scan:read" || latest.Reason != "missing_permission" || latest.OccurredAt.IsZero() ||
		grant.ActorID != "admin" || grant.Result != "success" || grant.ObjectID != "member" || grant.Role != access.Judge {
		t.Fatalf("unexpected audit denial or grant: %+v %+v", latest, grant)
	}
}
