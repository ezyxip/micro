//go:build integration

package integration

import (
	"bytes"
	"context"
	"crypto/rand"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ezyxip/micro/internal/answers/s3scans"
	"github.com/ezyxip/micro/internal/checkref"
)

func TestContainerWorkflow(t *testing.T) {
	s := newStack(t, "integration")
	s.role(http.MethodPut, "operator", "intake_operator")
	s.role(http.MethodPut, "operator", "judge")
	s.role(http.MethodPut, "commission", "appeal_commission_member")
	s.leaderFor("team")
	s.leaderFor("other")
	s.checkLargeReference()

	approvedSheet := s.acceptSheet("team", "first")
	s.checkScan(approvedSheet)
	first := s.recordCheck(approvedSheet)
	opened := s.submitAppeal("team", first, "first")
	restoreConfirmation := s.loseConfirmation(opened.id)
	const prefix = `{"changes":[{"taskCode":"q","verdict":"correct","comment":"`
	const suffix = `"}]}`
	command := prefix + strings.Repeat("x", (256<<10)-len(prefix)-len(suffix)) + suffix
	s.json(http.MethodPost, opened.url+"/uphold", s.commission, "", command, 200)
	restoreConfirmation()
	s.waitForExecution(opened, 1)
	history := s.history(approvedSheet)
	if len(history) != 2 || len(history[0].Findings) != 1 || len(history[1].Findings) != 1 || history[1].CheckVersionID != first || history[1].Findings[0].Verdict != "incorrect" ||
		history[0].Revision != 2 || history[0].PreviousCheckVersionID != first ||
		history[0].AppealID != opened.id ||
		history[0].Findings[0].Verdict != "correct" {
		t.Fatalf("unexpected approved history %+v", history)
	}

	rejectedSheet, rejectedVersion := s.sheet("other", "second")
	rejected := s.submitAppeal("other", rejectedVersion, "second")
	s.json(http.MethodPost, rejected.url+"/reject", s.commission, "", `{"reason":"Original finding confirmed"}`, 200)
	card := parse[struct {
		ExecutionStatus string
		Decision        struct{ Reason string }
	}](t, s.json(http.MethodGet, rejected.url, s.commission, "", "", 200))
	if card.ExecutionStatus != "rejected" || card.Decision.Reason != "Original finding confirmed" {
		t.Fatalf("unexpected rejected card %+v", card)
	}
	final := s.history(rejectedSheet)
	if len(final) != 1 || final[0].CheckVersionID != rejectedVersion {
		t.Fatalf("rejected appeal created a check: %+v", final)
	}
	var outbox int
	if err := s.db["appeals"].QueryRow(t.Context(), `SELECT count(*) FROM app.correction_outbox o JOIN app.appeals a ON a.id=o.appeal_id
		WHERE a.tournament_id=$1 AND a.team_participation_id='other'`, s.tournament).Scan(&outbox); err != nil || outbox != 0 {
		t.Fatalf("rejection created delivery: count=%d err=%v", outbox, err)
	}
}

type appealReference struct{ id, url string }

func (s *stack) submitAppeal(team, version, key string) appealReference {
	s.t.Helper()
	base := s.appeals + s.path() + "/appeals"
	body := `{"teamParticipationId":"` + team + `","contestedCheckVersionId":"` + version + `"}`
	value := parse[struct{ AppealID string }](s.t, s.json(http.MethodPost, base, s.leader, key, body, 201))
	if value.AppealID == "" {
		s.t.Fatal("missing appeal id")
	}
	return appealReference{id: value.AppealID, url: base + "/" + value.AppealID}
}

func (s *stack) checkScan(sheet string) {
	s.t.Helper()
	storage, err := s3scans.New(mustEnv(s.t, "TEST_SCAN_ENDPOINT"), mustEnv(s.t, "TEST_SCAN_BUCKET"), "us-east-1",
		mustEnv(s.t, "TEST_SCAN_ACCESS_KEY"), mustEnv(s.t, "TEST_SCAN_SECRET_KEY"))
	if err != nil {
		s.t.Fatal(err)
	}
	data := []byte("%PDF-1.4\ncontainer integration\n%%EOF")
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("scan", "sheet.pdf")
	if err != nil {
		s.t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		s.t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		s.t.Fatal(err)
	}
	path := sheet + "/attachments"
	uploaded := parse[struct{ ID string }](s.t, s.request(s.public, requestSpec{method: http.MethodPost, url: path, token: s.operator, contentType: form.FormDataContentType(), body: body.Bytes()}, 201))
	if uploaded.ID == "" {
		s.t.Fatal("missing attachment id")
	}
	s.t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := storage.Delete(ctx, uploaded.ID); err != nil {
			s.t.Error(err)
		}
	})
	s.json(http.MethodGet, path, s.operator, "", "", 403)
	metadata := parse[struct{ Items []struct{ ID string } }](s.t, s.json(http.MethodGet, path, s.leader, "", "", 200))
	if len(metadata.Items) != 1 || metadata.Items[0].ID != uploaded.ID {
		s.t.Fatalf("unexpected attachment list %+v", metadata)
	}
	s.json(http.MethodGet, path+"/"+uploaded.ID, s.operator, "", "", 403)
	got := s.request(s.public, requestSpec{method: http.MethodGet, url: path + "/" + uploaded.ID, token: s.leader}, 200)
	if !bytes.Equal(got, data) {
		s.t.Fatal("download changed file contents")
	}
}

type revision struct {
	CheckVersionID, PreviousCheckVersionID, AppealID string
	Revision                                         int
	Findings                                         []struct{ Verdict string }
}

func (s *stack) history(sheet string) []revision {
	s.t.Helper()
	return parse[struct{ Versions []revision }](s.t, s.json(http.MethodGet, sheet+"/checks", s.operator, "", "", 200)).Versions
}

func (s *stack) waitForExecution(appeal appealReference, attempts int) {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(s.t.Context(), 15*time.Second)
	defer cancel()
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	for {
		var delivery string
		var lastError string
		var n int
		err := s.db["appeals"].QueryRow(ctx, `SELECT status,attempts,coalesce(last_error,'') FROM app.correction_outbox WHERE appeal_id=$1`,
			appeal.id).Scan(&delivery, &n, &lastError)
		if err != nil {
			s.t.Fatal(err)
		}
		if delivery == "failed" {
			s.t.Fatalf("worker marked correction as failed: %s", lastError)
		}
		if delivery == "delivered" && n >= attempts {
			view := parse[struct{ ExecutionStatus string }](s.t, s.json(http.MethodGet, appeal.url, s.commission, "", "", 200))
			if view.ExecutionStatus != "correction_applied" {
				s.t.Fatalf("unexpected execution status %q", view.ExecutionStatus)
			}
			return
		}
		select {
		case <-ctx.Done():
			s.t.Fatal("correction did not complete in time")
		case <-tick.C:
		}
	}
}

// Fail confirmation once the real worker has received a successful answer.
// The worker loses its DB update while the check revision remains committed.
func (s *stack) loseConfirmation(appealID string) func() {
	s.t.Helper()
	name := "no_ack_" + strings.ToLower(rand.Text())
	db := s.db["appeals"]
	sql := "CREATE FUNCTION app." + name + "() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN " +
		"IF NEW.appeal_id=TG_ARGV[0] AND NEW.status='delivered' THEN " +
		"INSERT INTO app." + name + " VALUES (true); RETURN NULL; END IF; RETURN NEW; END $$"
	if _, err := db.Exec(s.t.Context(), "CREATE TABLE app."+name+" (seen boolean NOT NULL)"); err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := db.Exec(ctx, "DROP TABLE app."+name); err != nil {
			s.t.Error(err)
		}
	})
	if _, err := db.Exec(s.t.Context(), sql); err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := db.Exec(ctx, "DROP FUNCTION IF EXISTS app."+name+"() CASCADE"); err != nil {
			s.t.Error(err)
		}
	})
	literal := "'" + strings.ReplaceAll(appealID, "'", "''") + "'"
	if _, err := db.Exec(s.t.Context(), "CREATE TRIGGER "+name+" BEFORE UPDATE ON app.correction_outbox FOR EACH ROW EXECUTE FUNCTION app."+name+"("+literal+")"); err != nil {
		s.t.Fatal(err)
	}
	return func() {
		s.waitForLostConfirmation(appealID, name)
		if _, err := db.Exec(s.t.Context(), "DROP TRIGGER "+name+" ON app.correction_outbox"); err != nil {
			s.t.Fatal(err)
		}
		if _, err := db.Exec(s.t.Context(), "UPDATE app.correction_outbox SET leased_until=clock_timestamp() WHERE appeal_id=$1", appealID); err != nil {
			s.t.Fatal(err)
		}
	}
}

func (s *stack) waitForLostConfirmation(appealID, marker string) {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(s.t.Context(), 15*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		var revisions int
		if err := s.db["answers"].QueryRow(ctx, "SELECT count(*) FROM app.check_versions WHERE appeal_id=$1", appealID).Scan(&revisions); err != nil {
			s.t.Fatal(err)
		}
		var status, lastError string
		var leased bool
		if err := s.db["appeals"].QueryRow(ctx, "SELECT status,coalesce(last_error,''),lease_owner IS NOT NULL FROM app.correction_outbox WHERE appeal_id=$1", appealID).Scan(&status, &lastError, &leased); err != nil {
			s.t.Fatal(err)
		}
		if status == "failed" {
			s.t.Fatalf("worker failed before confirmation: %s", lastError)
		}
		var suppressed bool
		if err := s.db["appeals"].QueryRow(ctx, "SELECT EXISTS (SELECT FROM app."+marker+")").Scan(&suppressed); err != nil {
			s.t.Fatal(err)
		}
		if revisions == 1 && status == "pending" && leased && suppressed {
			return
		}
		select {
		case <-ctx.Done():
			s.t.Fatal("worker did not commit correction under lease")
		case <-tick.C:
		}
	}
}

func (s *stack) checkLargeReference() {
	s.t.Helper()
	var intake, check strings.Builder
	intake.WriteString(`{"teamParticipationId":"team","answers":[`)
	check.WriteString(`{"findings":[`)
	prefix := strings.Repeat("<", 240)
	for i := range 900 {
		if i != 0 {
			intake.WriteString(",")
			check.WriteString(",")
		}
		code := prefix + strconv.Itoa(i)
		intake.WriteString(`{"taskCode":"` + code + `","value":""}`)
		check.WriteString(`{"taskCode":"` + code + `","verdict":"incorrect"}`)
	}
	intake.WriteString("]}")
	check.WriteString("]}")
	const publicLimit = 256 << 10
	if check.Len() > publicLimit {
		s.t.Fatal("oversized public test fixture")
	}
	// Consume every byte of the public update budget while keeping codes that
	// expand sixfold in the reference response.
	payload := check.String() + strings.Repeat(" ", publicLimit-check.Len())
	game := s.answers + s.path() + "/games/game"
	sheet := parse[struct{ ID string }](s.t, s.json(http.MethodPost, game+"/answer-sheets", s.operator, "large-ref", intake.String(), 201))
	sheetURL := game + "/team-participations/team/answer-sheets/" + sheet.ID
	initial := parse[revision](s.t, s.json(http.MethodPost, sheetURL+"/checks", s.operator, "", payload, 201))
	path := mustEnv(s.t, "TEST_ANSWERS_INTERNAL_URL") + "/internal/v1/tournaments/" + s.tournament + "/team-participations/team/check-versions/" + initial.CheckVersionID
	ref := s.request(s.internal("appeals"), requestSpec{method: http.MethodGet, url: path}, 200)
	if len(ref) <= publicLimit || len(ref) > checkref.MaxResponseBytes {
		s.t.Fatalf("unexpected reference size %d", len(ref))
	}
	appeal := s.submitAppeal("team", initial.CheckVersionID, "large-ref")
	s.json(http.MethodPost, appeal.url+"/uphold", s.commission, "", `{"changes":[{"taskCode":"`+prefix+`0","verdict":"correct"}]}`, 200)
	s.waitForExecution(appeal, 1)
	history := s.history(sheetURL)
	if len(history) != 2 || history[0].AppealID != appeal.id || len(history[0].Findings) != 900 || history[0].Findings[0].Verdict != "correct" {
		s.t.Fatal("large check correction is missing or incomplete")
	}
}
