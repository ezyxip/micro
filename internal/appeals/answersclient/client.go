// Package answersclient reads owned check metadata from answers.
package answersclient

import (
	"context"
	"errors"
	"net/http"
	"net/url"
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

func (c *Client) GameForVersion(ctx context.Context, scope appeals.Scope, id string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	path := "/internal/v1/tournaments/" + url.PathEscape(scope.TournamentID) + "/team-participations/" +
		url.PathEscape(scope.TeamParticipationID) + "/check-versions/" + url.PathEscape(id)
	var ref struct {
		appeals.Scope
		GameID         string
		CheckVersionID string
		AnswerSheetID  string
	}
	status, err := servicehttp.ExchangeJSON(ctx, c.http, http.MethodGet, c.base+path, nil, &ref)
	if err != nil {
		return "", err
	}
	if status == http.StatusNotFound {
		return "", appeals.ErrNotFound
	}
	if status != http.StatusOK || ref.Scope != scope || ref.CheckVersionID != id ||
		!appeals.ValidID(ref.GameID) || !appeals.ValidID(ref.AnswerSheetID) {
		return "", errors.New("invalid answers lookup response")
	}
	return ref.GameID, nil
}
