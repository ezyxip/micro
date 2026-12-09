// Package checkref defines the v1 JSON response for scoped check lookup.
package checkref

import (
	"encoding/json"
	"errors"
)

// MaxResponseBytes bounds the same wire representation on both sides.
const MaxResponseBytes = 2 << 20

var ErrTooLarge = errors.New("check reference exceeds response limit")

type Response struct {
	TournamentID        string   `json:"tournamentId"`
	GameID              string   `json:"gameId"`
	TeamParticipationID string   `json:"teamParticipationId"`
	SheetID             string   `json:"answerSheetId"`
	ID                  string   `json:"checkVersionId"`
	TaskCodes           []string `json:"taskCodes"`
}

// Encode is also used before committing a version so validation matches the
// exact bytes returned by the endpoint, including JSON escaping.
func (r Response) Encode() ([]byte, error) {
	body, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	if len(body) > MaxResponseBytes {
		return nil, ErrTooLarge
	}
	return body, nil
}
