package access

import "slices"

type Role string

const (
	TournamentAdmin Role = "tournament_admin"
	IntakeOperator  Role = "intake_operator"
	Judge           Role = "judge"
	CheckCorrector  Role = "check_corrector"
	ScanReader      Role = "scan_reader"
	Commission      Role = "appeal_commission_member"
	Organizer       Role = "organizer"
	Registrar       Role = "registrar"
)

type Action string

const (
	ManageCommittee   Action = "committee:manage"
	ManageTeamLeader  Action = "team_leader:manage"
	ReadAudit         Action = "audit:read"
	CreateAnswerSheet Action = "answer_sheet:create"
	ReadAnswerSheet   Action = "answer_sheet:read"
	UploadScan        Action = "scan:upload"
	ReadScan          Action = "scan:read"
	ReadCheck         Action = "check:read"
	CreateCheck       Action = "check:create"
	CorrectCheck      Action = "check:correct"
	CreateAppeal      Action = "appeal:create"
	ReadAppeal        Action = "appeal:read"
	DecideAppeal      Action = "appeal:decide"
)

// The scope of a role is the whole tournament. Team leadership grants the
// separate team-scoped permissions in leaderPermits.
var rolePermissions = map[Role][]Action{
	TournamentAdmin: {ManageCommittee, ManageTeamLeader, ReadAudit},
	IntakeOperator:  {CreateAnswerSheet, ReadAnswerSheet, UploadScan},
	Judge:           {ReadAnswerSheet, ReadCheck, CreateCheck},
	CheckCorrector:  {CorrectCheck},
	ScanReader:      {ReadScan},
	Commission:      {ReadAppeal, DecideAppeal, ReadAnswerSheet, ReadCheck},
	Organizer:       {},
	Registrar:       {},
}

func knownRole(role Role) bool {
	_, ok := rolePermissions[role]
	return ok
}

func permits(role Role, action Action) bool {
	return slices.Contains(rolePermissions[role], action)
}

var leaderActions = []Action{CreateAppeal, ReadAppeal, ReadAnswerSheet, ReadCheck, ReadScan}

func leaderPermits(action Action) bool {
    return slices.Contains(leaderActions, action)
}

// Known reports whether action is in the service contract.
func (action Action) Known() bool {
	for role := range rolePermissions {
		if permits(role, action) {
			return true
		}
	}
	return leaderPermits(action)
}

// Valid checks the IDs that identify a tournament or team participation.
func (scope Scope) Valid() bool {
	return validID(scope.TournamentID) && (scope.TeamParticipationID == "" || validID(scope.TeamParticipationID))
}
