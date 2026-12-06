package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ezyxip/micro/internal/answers"
)

func TestLoadRules(t *testing.T) {
	opened := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	closed := opened.Add(time.Hour)
	window := intakeWindow{TournamentID: "t", GameID: "g", OpensAt: opened, ClosesAt: closed, Admitted: []string{"team"}}
	path := filepath.Join(t.TempDir(), "rules.json")
	write := func(windows ...intakeWindow) {
		t.Helper()
		data, err := json.Marshal(windows)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(window)
	rules, err := loadRules(path)
	if err != nil {
		t.Fatal(err)
	}
	scope := answers.GameScope{TournamentID: "t", GameID: "g", TeamParticipationID: "team"}
	for _, check := range []struct {
		at   time.Time
		want bool
	}{{opened.Add(-time.Nanosecond), false}, {opened, true}, {closed.Add(-time.Nanosecond), true}, {closed, false}} {
		if open, err := rules.IntakeOpen(t.Context(), scope, check.at); err != nil || open != check.want {
			t.Fatalf("%v: open=%t err=%v", check.at, open, err)
		}
	}
	if admitted, err := rules.TeamAdmitted(t.Context(), scope); err != nil || !admitted {
		t.Fatalf("known team: %t %v", admitted, err)
	}
	scope.TeamParticipationID = "unknown"
	if admitted, err := rules.TeamAdmitted(t.Context(), scope); err != nil || admitted {
		t.Fatalf("unknown team: %t %v", admitted, err)
	}
	scope.GameID = "unknown"
	if open, err := rules.IntakeOpen(t.Context(), scope, opened); err != nil || open {
		t.Fatalf("unknown game: %t %v", open, err)
	}
	write(window, window)
	if _, err := loadRules(path); err == nil {
		t.Fatal("duplicate game configuration accepted")
	}
}

func TestPartialAccessConfig(t *testing.T) {
	for _, key := range []string{"ACCESS_INTERNAL_URL", "AUTH_ISSUER", "AUTH_AUDIENCE", "AUTH_JWKS_URL"} {
		t.Setenv(key, "")
	}
	t.Setenv("AUTH_AUDIENCE", "partial")
	if _, err := loadAccessGate(); err == nil {
		t.Fatal("partial authorization configuration accepted")
	}
}
