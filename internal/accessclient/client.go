// Package accessclient implements the wire contract for access authorization.
package accessclient

import (
	"context"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/ezyxip/micro/internal/identity"
	"github.com/ezyxip/micro/internal/servicehttp"
)

var ErrDenied = errors.New("permission denied")

type Client struct {
	identity *identity.Verifier
	http     *http.Client
	base     string
}

func FromEnvironment(service string) (*Client, error) {
	endpoint := os.Getenv("ACCESS_INTERNAL_URL")
	issuer := os.Getenv("AUTH_ISSUER")
	if endpoint == "" && issuer == "" {
		return nil, nil
	}
	base, err := servicehttp.InternalEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	verifier, err := identity.NewVerifier(os.Getenv("APP_ENV"), issuer, os.Getenv("AUTH_AUDIENCE"), os.Getenv("AUTH_JWKS_URL"))
	if err != nil {
		return nil, err
	}
	client, err := servicehttp.TLSClient(os.Getenv(service+"_TLS_CERT_FILE"), os.Getenv(service+"_TLS_KEY_FILE"), os.Getenv("SERVICE_CA_FILE"))
	if err != nil {
		return nil, err
	}
	return &Client{identity: verifier, http: client, base: base}, nil
}

func (c *Client) Close() { c.http.CloseIdleConnections() }

func (c *Client) Authorize(ctx context.Context, bearer, action, tournament, team string) (string, error) {
	actor, err := c.identity.Subject(ctx, bearer)
	if err != nil {
		return "", err
	}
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
	var response struct{ Allowed *bool }
	status, err := servicehttp.ExchangeJSON(ctx, c.http, http.MethodPost, c.base+"/internal/v1/authorize", payload, &response)
	if err != nil || status != http.StatusOK || response.Allowed == nil {
		return "", identity.ErrUnavailable
	}
	if !*response.Allowed {
		return "", ErrDenied
	}
	return actor, nil
}
