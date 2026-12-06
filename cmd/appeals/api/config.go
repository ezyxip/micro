package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ezyxip/micro/internal/accessclient"
	"github.com/ezyxip/micro/internal/appeals"
	"github.com/ezyxip/micro/internal/appeals/answersclient"
	"github.com/ezyxip/micro/internal/appeals/httpapi"
	"github.com/ezyxip/micro/internal/identity"
	"github.com/ezyxip/micro/internal/servicehttp"
)

type windows map[[2]string][2]time.Time

func (w windows) Open(_ context.Context, tournament, game string, now time.Time) (bool, error) {
	bounds := w[[2]string{tournament, game}]
	return !now.Before(bounds[0]) && now.Before(bounds[1]), nil
}

type accessGate struct {
	authorization *accessclient.Client
	identity      *identity.Verifier
	transport     *http.Client
}

func loadAccessGate() (*accessGate, error) {
	endpoint, issuer, audience, jwks := os.Getenv("ACCESS_INTERNAL_URL"), os.Getenv("AUTH_ISSUER"), os.Getenv("AUTH_AUDIENCE"), os.Getenv("AUTH_JWKS_URL")
	if endpoint == "" && issuer == "" && audience == "" && jwks == "" {
		return nil, nil
	}
	verifier, err := identity.NewVerifier(os.Getenv("APP_ENV"), issuer, audience, jwks)
	if err != nil {
		return nil, err
	}
	client, err := servicehttp.TLSClient(os.Getenv("APPEALS_TLS_CERT_FILE"), os.Getenv("APPEALS_TLS_KEY_FILE"), os.Getenv("SERVICE_CA_FILE"))
	if err != nil {
		return nil, err
	}
	gate, err := accessclient.New(client, endpoint)
	if err != nil {
		client.CloseIdleConnections()
		return nil, err
	}
	return &accessGate{authorization: gate, identity: verifier, transport: client}, nil
}

func (g *accessGate) Close() { g.transport.CloseIdleConnections() }

func (g accessGate) Authorize(ctx context.Context, bearer, action string, scope appeals.Scope) (string, error) {
	actor, err := g.identity.Subject(ctx, bearer)
	if err == nil {
		err = g.authorization.Authorize(ctx, actor, action, scope.TournamentID, scope.TeamParticipationID)
	}
	switch {
	case errors.Is(err, identity.ErrInvalid):
		return "", httpapi.ErrUnauthenticated
	case errors.Is(err, accessclient.ErrDenied):
		return "", httpapi.ErrForbidden
	default:
		if err != nil {
			return "", err
		}
		return actor, nil
	}
}

func loadConfig(path string) (windows, error) {
	w := make(windows)
	if path == "" {
		return w, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("cannot read appeals rules")
	}
	var config struct {
		Windows []struct {
			TournamentID string    `json:"tournamentId"`
			GameID       string    `json:"gameId"`
			OpensAt      time.Time `json:"opensAt"`
			ClosesAt     time.Time `json:"closesAt"`
		} `json:"windows"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, errors.New("invalid appeals rules JSON")
	}
	for _, item := range config.Windows {
		key := [2]string{item.TournamentID, item.GameID}
		_, duplicate := w[key]
		if duplicate || !appeals.ValidID(item.TournamentID) || !appeals.ValidID(item.GameID) || item.OpensAt.IsZero() || !item.OpensAt.Before(item.ClosesAt) {
			return nil, errors.New("invalid appeals window")
		}
		w[key] = [2]time.Time{item.OpensAt, item.ClosesAt}
	}
	return w, nil
}

func setupAppeals(ctx context.Context, mux *http.ServeMux) (func(), error) {
	w, err := loadConfig(os.Getenv("APPEALS_RULES_FILE"))
	if err != nil {
		return nil, err
	}
	access, err := loadAccessGate()
	if err != nil {
		return nil, err
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		if access != nil || len(w) > 0 {
			return nil, errors.New("DATABASE_URL required")
		}
		return func() {}, nil
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, errors.New("invalid appeals database settings")
	}
	store := appeals.NewPostgres(pool)
	api := httpapi.API{Intake: appeals.Intake{Store: store, Window: w}, Decisions: store, Views: store, Now: time.Now}
	closeResources := pool.Close
	if access != nil {
		client, err := servicehttp.TLSClient(os.Getenv("APPEALS_TLS_CERT_FILE"), os.Getenv("APPEALS_TLS_KEY_FILE"), os.Getenv("SERVICE_CA_FILE"))
		if err == nil {
			var references *answersclient.Client
			references, err = answersclient.New(client, os.Getenv("ANSWERS_INTERNAL_URL"))
			if err == nil {
				api.Intake.Versions, api.ChangeTasks, api.Targets = references, references, store
			}
		}
		if err != nil {
			access.Close()
			pool.Close()
			return nil, err
		}
		api.Gate = access
		closeResources = func() { client.CloseIdleConnections(); access.Close(); pool.Close() }
	}
	mux.HandleFunc("GET /readyz", servicehttp.Ready(pool.Ping))
	api.Register(mux)
	return closeResources, nil
}
