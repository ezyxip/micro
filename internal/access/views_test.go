package access

import (
	"slices"
	"testing"
)

func TestPermissionViews(t *testing.T) {
	v := tournamentWithAdmin(t, "A")
	admin := Actor{UserID: "admin"}
	if err := v.AssignRole(admin, "z", Judge); err != nil {
		t.Fatal(err)
	}
	if err := v.ConfirmLeader(admin, "team", "z"); err != nil {
		t.Fatal(err)
	}
	view := v.Permissions("z", Scope{TournamentID: "A", TeamParticipationID: "team"})
	if !slices.Equal(view.Roles, []Role{Judge}) || !view.TeamLeader ||
		!slices.Contains(view.Actions, ReadScan) || !slices.Contains(view.Actions, CreateCheck) {
		t.Fatalf("unexpected scoped permissions: %+v", view)
	}
	if slices.Contains(v.Permissions("z", Scope{TournamentID: "A"}).Actions, ReadScan) {
		t.Fatal("leadership entitlement applied to whole tournament")
	}
	roster := v.Committee()
	roster[1].Roles[0] = ScanReader
	if roster[0].UserID != "admin" || roster[1].UserID != "z" ||
		v.Authorize("z", ReadScan, Scope{TournamentID: "A"}) {
		t.Fatal("roster should be sorted and independent of domain state")
	}
}
