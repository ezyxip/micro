//go:build integration

package integration

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"testing"
	"time"

	"github.com/ezyxip/micro/internal/answers/s3scans"
)

func TestContainerWorkflow(t *testing.T) {
	s := newStack(t, "integration")
	s.role(http.MethodPut, "operator", "intake_operator")
	s.role(http.MethodPut, "operator", "judge")
	s.role(http.MethodPut, "commission", "appeal_commission_member")
	s.leaderFor("team")
	s.leaderFor("other")

	approvedSheet := s.acceptSheet("team", "first")
	s.checkScan(approvedSheet)
	first := s.recordCheck(approvedSheet)
	opened := s.submitAppeal("team", first, "first")
	s.json(http.MethodPost, opened+"/uphold", s.commission, "", `{"changes":[{"taskCode":"q","verdict":"correct"}]}`, 200)
	s.waitForExecution(opened, 1)
	history := s.history(approvedSheet)
	if len(history) != 2 || history[1].CheckVersionID != first || history[1].Findings[0].Verdict != "incorrect" ||
		history[0].Revision != 2 || history[0].PreviousCheckVersionID != first ||
		history[0].AppealID != opened[len(s.appeals+s.path()+"/appeals/"):] ||
		history[0].Findings[0].Verdict != "correct" {
		t.Fatalf("unexpected approved history %+v", history)
	}

	// The worker sees the same persisted delivery a second time.
	appealID := history[0].AppealID
	tag, err := s.db["appeals"].Exec(t.Context(), `UPDATE app.correction_outbox SET status='pending',available_at=clock_timestamp()
		WHERE appeal_id=$1 AND status='delivered'`, appealID)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("could not requeue delivered correction: %v", err)
	}
	s.waitForExecution(opened, 2)
	replayed := s.history(approvedSheet)
	if len(replayed) != 2 || replayed[0].CheckVersionID != history[0].CheckVersionID {
		t.Fatalf("redelivery created a new check: %+v", replayed)
	}

	rejectedSheet, rejectedVersion := s.sheet("other", "second")
	rejected := s.submitAppeal("other", rejectedVersion, "second")
	s.json(http.MethodPost, rejected+"/reject", s.commission, "", `{"reason":"Original finding confirmed"}`, 200)
	card := parse[struct {
		ExecutionStatus string
		Decision        struct{ Reason string }
	}](t, s.json(http.MethodGet, rejected, s.commission, "", "", 200))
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

func (s *stack) submitAppeal(team, version, key string) string {
	s.t.Helper()
	base := s.appeals + s.path() + "/appeals"
	body := `{"teamParticipationId":"` + team + `","contestedCheckVersionId":"` + version + `"}`
	value := parse[struct{ AppealID string }](s.t, s.json(http.MethodPost, base, s.leader, key, body, 201))
	if value.AppealID == "" {
		s.t.Fatal("missing appeal id")
	}
	return base + "/" + value.AppealID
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
	uploaded := parse[struct{ ID string }](s.t, s.request(s.public, http.MethodPost, path, s.operator, "", form.FormDataContentType(), body.Bytes(), 201))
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
	s.json(http.MethodGet, path+"/"+uploaded.ID, s.operator, "", "", 403)
	got := s.request(s.public, http.MethodGet, path+"/"+uploaded.ID, s.leader, "", "", nil, 200)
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

func (s *stack) waitForExecution(appealURL string, attempts int) {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(s.t.Context(), 15*time.Second)
	defer cancel()
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	for {
		var delivery string
		var n int
		err := s.db["appeals"].QueryRow(ctx, `SELECT o.status,o.attempts FROM app.correction_outbox o
			JOIN app.appeals a ON a.id=o.appeal_id WHERE a.tournament_id=$1 AND a.team_participation_id='team'`,
			s.tournament).Scan(&delivery, &n)
		if err != nil {
			s.t.Fatal(err)
		}
		if delivery == "failed" {
			s.t.Fatal("worker marked correction as failed")
		}
		if delivery == "delivered" && n >= attempts {
			view := parse[struct{ ExecutionStatus string }](s.t, s.json(http.MethodGet, appealURL, s.commission, "", "", 200))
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
