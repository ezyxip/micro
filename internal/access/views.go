package access

import (
	"slices"
	"sort"
)

type CommitteeMember struct {
	UserID string `json:"userId"`
	Roles  []Role `json:"roles"`
}

type Permissions struct {
	Roles      []Role   `json:"roles"`
	TeamLeader bool     `json:"teamLeader"`
	Actions    []Action `json:"actions"`
}

func (t *Tournament) Committee() []CommitteeMember {
	members := make([]CommitteeMember, 0, len(t.members))
	for userID := range t.members {
		members = append(members, CommitteeMember{UserID: userID, Roles: t.roles(userID)})
	}
	sort.Slice(members, func(i, j int) bool { return members[i].UserID < members[j].UserID })
	return members
}

func (t *Tournament) Permissions(userID string, scope Scope) Permissions {
	view := Permissions{Roles: []Role{}, Actions: []Action{}}
	if !validID(userID) || !scope.Valid() || scope.TournamentID != t.id {
		return view
	}
	view.Roles = t.roles(userID)
	view.TeamLeader = scope.TeamParticipationID != "" && t.leaders[scope.TeamParticipationID] == userID
	for _, action := range []Action{
		ManageCommittee, ManageTeamLeader, ReadAudit, CreateAnswerSheet, ReadAnswerSheet, UploadScan, ReadScan,
		ReadCheck, CreateCheck, CorrectCheck, CreateAppeal, ReadAppeal, DecideAppeal,
	} {
		if t.Authorize(userID, action, scope) {
			view.Actions = append(view.Actions, action)
		}
	}
	slices.Sort(view.Actions)
	return view
}

func (t *Tournament) roles(userID string) []Role {
	roles := make([]Role, 0, len(t.members[userID]))
	for role := range t.members[userID] {
		roles = append(roles, role)
	}
	slices.Sort(roles)
	return roles
}
