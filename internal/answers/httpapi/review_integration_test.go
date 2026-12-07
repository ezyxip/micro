//go:build integration

package httpapi

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ezyxip/micro/internal/answers"
	"github.com/ezyxip/micro/internal/checkref"
)

func readBody[T any](t *testing.T, response *httptest.ResponseRecorder) T {
	t.Helper()
	var result T
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestReviewHTTP(t *testing.T) {
	api, tournament := testAPI(t)
	mux := http.NewServeMux()
	api.RegisterPublic(mux)
	game := "/v1/tournaments/" + tournament + "/games/game"
	intake := `{"teamParticipationId":"team","answers":[{"taskCode":"q","value":"x"}]}`
	sheet := readBody[answers.AnswerSheet](t, call(t, mux, http.MethodPost, game+"/answer-sheets", intake, "fixture", "key", 201))
	path := game + "/team-participations/team/answer-sheets/" + sheet.ID
	if response := call(t, mux, http.MethodGet, game+"/review-queue", "", "fixture", "", 200); !strings.Contains(response.Body.String(), sheet.ID) {
		t.Fatal("missing pending sheet")
	}
	call(t, mux, http.MethodGet, path, "", "fixture", "", 200)
	call(t, mux, http.MethodGet, path+"-missing", "", "fixture", "", 404)
	call(t, mux, http.MethodGet, strings.Replace(path, "/team/", "/foreign/", 1), "", "fixture", "", 404)

	first := `{"findings":[{"taskCode":"q","verdict":"incorrect"}]}`
	version := readBody[answers.CheckVersion](t, call(t, mux, http.MethodPost, path+"/checks", first, "fixture", "", 201))
	call(t, mux, http.MethodPost, path+"/checks", first, "fixture", "", 409)
	call(t, mux, http.MethodPost, path+"/check-corrections", `{"expectedRevision":1,"findings":[{"taskCode":"q","verdict":"correct"}]}`, "fixture", "", 422)
	correction := `{"expectedRevision":1,"reason":"reviewed","findings":[{"taskCode":"q","verdict":"correct"}]}`
	call(t, mux, http.MethodPost, path+"/check-corrections", correction, "fixture", "", 201)
	call(t, mux, http.MethodPost, path+"/check-corrections", correction, "fixture", "", 409)
	history := readBody[struct{ Versions []answers.CheckVersion }](t, call(t, mux, http.MethodGet, path+"/checks", "", "fixture", "", 200))
	if len(history.Versions) != 2 || history.Versions[0].PreviousVersionID != version.ID ||
		history.Versions[0].Reason != "reviewed" || history.Versions[0].AuthorID != "operator" {
		t.Fatalf("unexpected history %+v", history)
	}
	if response := call(t, mux, http.MethodGet, game+"/review-queue", "", "fixture", "", 200); strings.Contains(response.Body.String(), sheet.ID) {
		t.Fatal("reviewed sheet remained pending")
	}
	reference := "/internal/v1/tournaments/" + tournament + "/team-participations/team/check-versions/" + version.ID
	call(t, mux, http.MethodGet, reference, "", "fixture", "", 404)
	testReferenceTLS(t, api, reference, sheet.ID, version.ID)
}

func testReferenceTLS(t *testing.T, api API, path, sheetID, versionID string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{"appeals"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	raw, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := x509.ParseCertificate(raw)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(peer)
	mux := http.NewServeMux()
	api.RegisterInternal(mux)
	server := httptest.NewUnstartedServer(mux)
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots}
	server.StartTLS()
	defer server.Close()
	client := server.Client()
	if response, err := client.Get(server.URL + path); err == nil {
		_ = response.Body.Close()
		t.Fatal("accepted a request without client certificate")
	}
	transport := client.Transport.(*http.Transport).Clone()
	transport.TLSClientConfig.Certificates = []tls.Certificate{{Certificate: [][]byte{raw}, PrivateKey: key}}
	client = &http.Client{Transport: transport, Timeout: 3 * time.Second}
	defer transport.CloseIdleConnections()
	for _, entry := range []struct {
		path string
		want int
	}{{path, 200}, {strings.Replace(path, "/team/", "/foreign/", 1), 404}, {path + "-missing", 404}} {
		response, err := client.Get(server.URL + entry.path)
		if err != nil {
			t.Fatal(err)
		}
		var ref checkref.Response
		err = json.NewDecoder(response.Body).Decode(&ref)
		if closeErr := response.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		if response.StatusCode != entry.want || err != nil ||
			(entry.want == 200 && (ref.ID != versionID || ref.SheetID != sheetID || ref.GameID != "game")) {
			t.Fatalf("unexpected reference %+v status=%d err=%v", ref, response.StatusCode, err)
		}
	}
	// Execute through the same verified TLS peer and confirm an HTTP replay.
	scope := strings.Split(path, "/")
	payload, err := json.Marshal(map[string]any{
		"tournamentId": scope[4], "teamParticipationId": scope[6], "contestedCheckVersionId": versionID,
		"decision": map[string]any{"actorId": "commission", "decidedAt": time.Now().UTC(),
			"changes": []map[string]string{{"taskCode": "q", "comment": "approved"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var recorded string
	for range 2 {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, server.URL+"/internal/v1/appeal-corrections/a1", bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var applied struct{ CheckVersionID string }
		err = json.NewDecoder(response.Body).Decode(&applied)
		if closeErr := response.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		if response.StatusCode != 200 || err != nil || applied.CheckVersionID == "" ||
			(recorded != "" && recorded != applied.CheckVersionID) {
			t.Fatalf("unexpected correction status=%d value=%+v err=%v", response.StatusCode, applied, err)
		}
		recorded = applied.CheckVersionID
	}

}
