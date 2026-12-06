//go:build integration

package integration

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ezyxip/micro/internal/accessclient"
	"github.com/ezyxip/micro/internal/appeals"
	"github.com/ezyxip/micro/internal/appeals/answersclient"
)

func TestAuthorizationAndLookupClientFailures(t *testing.T) {
	for _, test := range []struct {
		body string
		want error
	}{{`{"allowed":false}`, accessclient.ErrDenied}, {`{}`, accessclient.ErrUnavailable}} {
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if _, err := fmt.Fprint(w, test.body); err != nil {
				t.Error(err)
			}
		}))
		t.Cleanup(server.Close)
		client, err := accessclient.New(server.Client(), server.URL)
		if err != nil {
			t.Fatal(err)
		}
		if err := client.Authorize(t.Context(), "user", "scan:read", "t", "p"); !errors.Is(err, test.want) {
			t.Errorf("authorization body %s: %v", test.body, err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 0)
		err = client.Authorize(ctx, "user", "scan:read", "t", "p")
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, accessclient.ErrUnavailable) {
			t.Errorf("authorization timeout: %v", err)
		}
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if _, err := fmt.Fprint(w, `{"tournamentId":"t","teamParticipationId":"foreign","checkVersionId":"v","answerSheetId":"s","gameId":"g","taskCodes":["A"]}`); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	client, err := answersclient.New(server.Client(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if game, err := client.GameForVersion(t.Context(), appeals.Scope{TournamentID: "t", TeamParticipationID: "p"}, "v"); err == nil || game != "" {
		t.Errorf("foreign scope accepted: %q, %v", game, err)
	}
}
