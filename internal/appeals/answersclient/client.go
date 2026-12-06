// Package answersclient reads owned check metadata from answers.
package answersclient

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/ezyxip/micro/internal/appeals"
	"github.com/ezyxip/micro/internal/servicehttp"
)

type Client struct {
	http *http.Client
	base string
}

func New(httpClient *http.Client, endpoint string) (*Client, error) {
	base, err := servicehttp.InternalEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	return &Client{http: httpClient, base: base}, nil
}

type checkReference struct {
	TournamentID        string   `json:"tournamentId"`
	TeamParticipationID string   `json:"teamParticipationId"`
	GameID              string   `json:"gameId"`
	CheckVersionID      string   `json:"checkVersionId"`
	AnswerSheetID       string   `json:"answerSheetId"`
	TaskCodes           []string `json:"taskCodes"`
}

func (c *Client) GameForVersion(ctx context.Context, scope appeals.Scope, id string) (string, error) {
	ref, err := c.reference(ctx, scope, id)
	return ref.GameID, err
}

func (c *Client) VerifyChangeTasks(ctx context.Context, scope appeals.Scope, id string, changes []appeals.Change) error {
	ref, err := c.reference(ctx, scope, id)
	if err != nil {
		return err
	}
	if len(ref.TaskCodes) == 0 {
		return errors.New("answers lookup missing task codes")
	}
	for _, change := range changes {
		if !slices.Contains(ref.TaskCodes, change.TaskCode) {
			return appeals.ErrInvalid
		}
	}
	return nil
}

func (c *Client) reference(ctx context.Context, scope appeals.Scope, id string) (checkReference, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	path := "/internal/v1/tournaments/" + url.PathEscape(scope.TournamentID) + "/team-participations/" +
		url.PathEscape(scope.TeamParticipationID) + "/check-versions/" + url.PathEscape(id)
	var ref checkReference
	status, err := servicehttp.ExchangeJSON(ctx, c.http, http.MethodGet, c.base+path, nil, &ref)
	if err != nil {
		return checkReference{}, err
	}
	if status == http.StatusNotFound {
		return checkReference{}, appeals.ErrNotFound
	}
	if status != http.StatusOK || ref.TournamentID != scope.TournamentID || ref.TeamParticipationID != scope.TeamParticipationID || ref.CheckVersionID != id ||
		!appeals.ValidID(ref.GameID) || !appeals.ValidID(ref.AnswerSheetID) {
		return checkReference{}, errors.New("invalid answers lookup response")
	}
	return ref, nil
}
