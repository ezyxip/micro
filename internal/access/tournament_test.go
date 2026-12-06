package access

import (
	"errors"
	"testing"
)

func tournamentWithAdmin(t *testing.T, id string) *Tournament {
	t.Helper()
	tournament, err := NewTournament(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := tournament.AssignRole(Actor{TrustedService: true}, "admin", TournamentAdmin); err != nil {
		t.Fatal(err)
	}
	return tournament
}

func TestRolePermissions(t *testing.T) {
	tournament := tournamentWithAdmin(t, "A")
	actor := Actor{UserID: "admin"}
	scope := Scope{TournamentID: "A", TeamParticipationID: "team"}
	if err := tournament.AssignRole(actor, "judge", Judge); err != nil {
		t.Fatal(err)
	}
	if !tournament.Authorize("judge", CreateCheck, scope) || tournament.Authorize("judge", CorrectCheck, scope) ||
		tournament.Authorize("judge", ReadScan, scope) {
		t.Fatal("judge must only have the permissions of the assigned role")
	}
	if err := tournament.AssignRole(actor, "judge", CheckCorrector); err != nil {
		t.Fatal(err)
	}
	if err := tournament.AssignRole(actor, "judge", ScanReader); err != nil {
		t.Fatal(err)
	}
	if !tournament.Authorize("judge", CorrectCheck, scope) || !tournament.Authorize("judge", ReadScan, scope) ||
		tournament.Authorize("judge", Action("unknown"), scope) {
		t.Fatal("unexpected permissions after combining roles")
	}
	if err := tournament.RevokeRole(actor, "judge", CheckCorrector); err != nil {
		t.Fatal(err)
	}
	if tournament.Authorize("judge", CorrectCheck, scope) || !tournament.Authorize("judge", CreateCheck, scope) {
		t.Fatal("revoking one role must preserve the other roles")
	}
}

func TestAdministrationIsScopedAndProtected(t *testing.T) {
	first := tournamentWithAdmin(t, "A")
	second, err := NewTournament("B")
	if err != nil {
		t.Fatal(err)
	}
	admin := Actor{UserID: "admin"}
	if err := second.AssignRole(admin, "other", Judge); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected tournament B to reject administrator of A, got %v", err)
	}
	if first.Authorize("admin", ManageCommittee, Scope{TournamentID: "B"}) {
		t.Fatal("permissions from A leaked into B")
	}
	if err := first.RemoveMember(admin, "admin"); !errors.Is(err, ErrLastAdministrator) {
		t.Fatalf("expected last administrator protection, got %v", err)
	}
	if err := first.RevokeRole(admin, "admin", TournamentAdmin); !errors.Is(err, ErrLastAdministrator) {
		t.Fatalf("expected last administrator role protection, got %v", err)
	}
	if err := first.AssignRole(admin, "backup", TournamentAdmin); err != nil {
		t.Fatal(err)
	}
	if err := first.RemoveMember(Actor{UserID: "backup"}, "admin"); err != nil {
		t.Fatal(err)
	}
	if first.Authorize("admin", ManageCommittee, Scope{TournamentID: "A"}) {
		t.Fatal("removed administrator still has permissions")
	}
}

func TestTeamLeadership(t *testing.T) {
	tournament := tournamentWithAdmin(t, "A")
	admin := Actor{UserID: "admin"}
	own := Scope{TournamentID: "A", TeamParticipationID: "team"}
	other := Scope{TournamentID: "A", TeamParticipationID: "other"}
	if err := tournament.ConfirmLeader(Actor{UserID: "leader"}, "team", "leader"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected self-confirmation to be denied, got %v", err)
	}
	if err := tournament.ConfirmLeader(admin, "team", "leader"); err != nil {
		t.Fatal(err)
	}
	if !tournament.Authorize("leader", ReadScan, own) ||
		!tournament.Authorize("leader", CreateAppeal, own) ||
		tournament.Authorize("leader", ReadScan, other) ||
		tournament.Authorize("leader", ReadScan, Scope{TournamentID: "A"}) ||
		tournament.Authorize("leader", DecideAppeal, own) {
		t.Fatal("unexpected team leader scope or permissions")
	}
	if err := tournament.RemoveMember(admin, "leader"); err != nil {
		t.Fatal(err)
	}
	if !tournament.Authorize("leader", ReadScan, own) {
		t.Fatal("team leadership must be independent of committee membership")
	}
	if err := tournament.ConfirmLeader(admin, "team", "replacement"); err != nil {
		t.Fatal(err)
	}
	if err := tournament.RevokeLeader(admin, "team", "leader"); err != nil {
		t.Fatal(err)
	}
	if tournament.Authorize("leader", ReadScan, own) || !tournament.Authorize("replacement", ReadScan, own) {
		t.Fatal("leadership replacement failed")
	}
	if err := tournament.RevokeLeader(admin, "team", "replacement"); err != nil {
		t.Fatal(err)
	}
	if tournament.Authorize("replacement", ReadScan, own) {
		t.Fatal("revoked leadership still grants scan access")
	}
}

func TestBootstrapScopeAndInvalidIDs(t *testing.T) {
	tournament := tournamentWithAdmin(t, "A")
	bootstrap := Actor{TrustedService: true}
	for _, err := range []error{
		tournament.AssignRole(bootstrap, "someone", Judge),
		tournament.RevokeRole(bootstrap, "admin", TournamentAdmin),
		tournament.RemoveMember(bootstrap, "admin"),
		tournament.ConfirmLeader(bootstrap, "team", "someone"),
		tournament.RevokeLeader(bootstrap, "team", "someone"),
	} {
		if !errors.Is(err, ErrForbidden) {
			t.Errorf("bootstrap attempted another mutation: %v", err)
		}
	}
	for _, id := range []string{"a\x00b", "a\xffb"} {
		if _, err := NewTournament(id); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("invalid tournament ID %q: %v", id, err)
		}
		if err := tournament.AssignRole(bootstrap, id, TournamentAdmin); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("invalid user ID %q: %v", id, err)
		}
	}
}
