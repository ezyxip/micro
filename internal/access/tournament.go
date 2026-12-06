// Package access models committee memberships and team leadership within a tournament.
package access

import (
	"errors"
	"strings"
	"unicode/utf8"
)

var (
	ErrForbidden         = errors.New("insufficient tournament permissions")
	ErrInvalidInput      = errors.New("invalid access input")
	ErrLastAdministrator = errors.New("cannot remove the last tournament administrator")
)

// Actor identifies a user or the authenticated administrator bootstrap service.
// TrustedService only authorizes assignment of the administrator role.
type Actor struct {
	UserID         string
	TrustedService bool
}

type Scope struct {
	TournamentID        string
	TeamParticipationID string // Empty for a tournament-wide resource.
}

// Tournament must be loaded and updated as one consistency boundary when
// persisted. Its mutations are serialized by the caller.
type Tournament struct {
	id      string
	members map[string]map[Role]struct{}
	leaders map[string]string
	changed bool
}

func NewTournament(id string) (*Tournament, error) {
	if !validID(id) {
		return nil, ErrInvalidInput
	}
	return &Tournament{id: id, members: make(map[string]map[Role]struct{}), leaders: make(map[string]string)}, nil
}

func (t *Tournament) AssignRole(actor Actor, userID string, role Role) error {
	if !validID(userID) || !knownRole(role) {
		return ErrInvalidInput
	}
	bootstrap := actor.TrustedService && actor.UserID == "" && role == TournamentAdmin
	if !bootstrap && !t.canManage(actor, ManageCommittee) {
		return ErrForbidden
	}
	roles := t.members[userID]
	if roles == nil {
		roles = make(map[Role]struct{})
		t.members[userID] = roles
	}
	if _, exists := roles[role]; !exists {
		roles[role] = struct{}{}
		t.changed = true
	}
	return nil
}

func (t *Tournament) RevokeRole(actor Actor, userID string, role Role) error {
	if !validID(userID) || !knownRole(role) {
		return ErrInvalidInput
	}
	if !t.canManage(actor, ManageCommittee) {
		return ErrForbidden
	}
	if role == TournamentAdmin && t.lastAdministrator(userID) {
		return ErrLastAdministrator
	}
	roles := t.members[userID]
	if _, exists := roles[role]; exists {
		delete(roles, role)
		t.changed = true
	}
	if len(roles) == 0 {
		delete(t.members, userID)
	}
	return nil
}

func (t *Tournament) RemoveMember(actor Actor, userID string) error {
	if !validID(userID) {
		return ErrInvalidInput
	}
	if !t.canManage(actor, ManageCommittee) {
		return ErrForbidden
	}
	if t.lastAdministrator(userID) {
		return ErrLastAdministrator
	}
	if _, exists := t.members[userID]; exists {
		delete(t.members, userID)
		t.changed = true
	}
	return nil
}

func (t *Tournament) ConfirmLeader(actor Actor, participationID, userID string) error {
	if !validID(participationID) || !validID(userID) {
		return ErrInvalidInput
	}
	if !t.canManage(actor, ManageTeamLeader) {
		return ErrForbidden
	}
	if t.leaders[participationID] != userID {
		t.leaders[participationID] = userID
		t.changed = true
	}
	return nil
}

func (t *Tournament) RevokeLeader(actor Actor, participationID, userID string) error {
	if !validID(participationID) || !validID(userID) {
		return ErrInvalidInput
	}
	if !t.canManage(actor, ManageTeamLeader) {
		return ErrForbidden
	}
	// A delayed revoke for a former leader must not revoke their replacement.
	if t.leaders[participationID] == userID {
		delete(t.leaders, participationID)
		t.changed = true
	}
	return nil
}

func (t *Tournament) Authorize(userID string, action Action, scope Scope) bool {
	if !validID(userID) || scope.TournamentID != t.id ||
		(scope.TeamParticipationID != "" && !validID(scope.TeamParticipationID)) {
		return false
	}
	for role := range t.members[userID] {
		if permits(role, action) {
			return true
		}
	}
	return scope.TeamParticipationID != "" && t.leaders[scope.TeamParticipationID] == userID &&
		leaderPermits(action)
}

func (t *Tournament) canManage(actor Actor, action Action) bool {
	if actor.TrustedService {
		return false
	}
	return t.Authorize(actor.UserID, action, Scope{TournamentID: t.id})
}

func (t *Tournament) lastAdministrator(userID string) bool {
	if _, isAdmin := t.members[userID][TournamentAdmin]; !isAdmin {
		return false
	}
	for member, roles := range t.members {
		if _, isAdmin := roles[TournamentAdmin]; member != userID && isAdmin {
			return false
		}
	}
	return true
}

func validID(id string) bool {
	return id != "" && len(id) <= 256 && utf8.ValidString(id) && !strings.ContainsRune(id, 0) && strings.TrimSpace(id) == id
}
