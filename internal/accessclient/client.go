// Package accessclient implements the wire contract for access authorization.
package accessclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/ezyxip/micro/internal/servicehttp"
)

var (
	ErrDenied      = errors.New("permission denied")
	ErrUnavailable = errors.New("access authorization unavailable")
)

type Client struct {
	http *http.Client
	base string
}

func New(client *http.Client, endpoint string) (*Client, error) {
	base, err := servicehttp.InternalEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	return &Client{http: client, base: base}, nil
}

func (c *Client) Authorize(ctx context.Context, actor, action, tournament, team string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	kind := "tournament"
	if team != "" {
		kind = "team_participation"
	}
	payload := struct {
		Subject    string            `json:"subject"`
		Action     string            `json:"action"`
		Tournament string            `json:"tournamentId"`
		Resource   map[string]string `json:"resource"`
	}{actor, action, tournament, map[string]string{"kind": kind}}
	if team != "" {
		payload.Resource["teamParticipationId"] = team
	}
	var response struct {
		Allowed *bool `json:"allowed"`
	}
	status, err := servicehttp.ExchangeJSON(ctx, c.http, http.MethodPost, c.base+"/internal/v1/authorize", payload, &response, 256<<10)
	switch {
	case err != nil:
		return fmt.Errorf("%w: exchange authorization (HTTP %d): %w", ErrUnavailable, status, err)
	case status != http.StatusOK:
		return fmt.Errorf("%w: unexpected HTTP status %d", ErrUnavailable, status)
	case response.Allowed == nil:
		return fmt.Errorf("%w: response missing allowed", ErrUnavailable)
	case !*response.Allowed:
		return ErrDenied
	default:
		return nil
	}
}
