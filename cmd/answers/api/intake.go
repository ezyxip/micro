package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ezyxip/micro/internal/accessclient"
	"github.com/ezyxip/micro/internal/answers"
	"github.com/ezyxip/micro/internal/answers/httpapi"
	"github.com/ezyxip/micro/internal/answers/s3scans"
	"github.com/ezyxip/micro/internal/identity"
	"github.com/ezyxip/micro/internal/servicehttp"
)

type intakeWindow struct {
	TournamentID string    `json:"tournamentId"`
	GameID       string    `json:"gameId"`
	OpensAt      time.Time `json:"opensAt"`
	ClosesAt     time.Time `json:"closesAt"`
	Admitted     []string  `json:"admittedTeamParticipationIds"`
}

type intakeRules map[[2]string]intakeWindow

func (rules intakeRules) IntakeOpen(_ context.Context, scope answers.GameScope, now time.Time) (bool, error) {
	window := rules[[2]string{scope.TournamentID, scope.GameID}]
	return !now.Before(window.OpensAt) && now.Before(window.ClosesAt), nil
}

func (rules intakeRules) TeamAdmitted(_ context.Context, scope answers.GameScope) (bool, error) {
	window := rules[[2]string{scope.TournamentID, scope.GameID}]
	return slices.Contains(window.Admitted, scope.TeamParticipationID), nil
}

func loadRules(path string) (intakeRules, error) {
	rules := make(intakeRules)
	if path == "" {
		return rules, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("cannot read answers intake configuration")
	}
	var windows []intakeWindow
	if err := json.Unmarshal(data, &windows); err != nil {
		return nil, errors.New("invalid answers intake configuration")
	}
	for _, window := range windows {
		key := [2]string{window.TournamentID, window.GameID}
		if !answers.ValidID(window.TournamentID) || !answers.ValidID(window.GameID) ||
			window.OpensAt.IsZero() || !window.OpensAt.Before(window.ClosesAt) {
			return nil, errors.New("invalid answers intake window")
		}
		if _, exists := rules[key]; exists {
			return nil, errors.New("duplicate answers intake window")
		}
		for _, team := range window.Admitted {
			if !answers.ValidID(team) {
				return nil, errors.New("invalid admitted team ID")
			}
		}
		rules[key] = window
	}
	return rules, nil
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
	client, err := servicehttp.TLSClient(os.Getenv("ANSWERS_TLS_CERT_FILE"), os.Getenv("ANSWERS_TLS_KEY_FILE"), os.Getenv("SERVICE_CA_FILE"))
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

func (g accessGate) Authorize(ctx context.Context, bearer, action string, scope answers.GameScope) (string, error) {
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

func setupAnswers(ctx context.Context, mux *http.ServeMux) (*http.Server, func(), error) {
	client, err := loadAccessGate()
	if err != nil {
		return nil, nil, err
	}
	rules, err := loadRules(os.Getenv("ANSWERS_RULES_FILE"))
	if err != nil {
		return nil, nil, err
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		if client != nil || len(rules) != 0 || os.Getenv("ANSWERS_INTERNAL_ADDR") != "" {
			return nil, nil, errors.New("DATABASE_URL required for answers intake")
		}
		return nil, func() {}, nil
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, nil, errors.New("invalid answers database configuration")
	}
	scanConfig := pool.Config()
	scanConfig.MaxConns, scanConfig.MinConns, scanConfig.MinIdleConns = 2, 0, 0
	scanPool, err := pgxpool.NewWithConfig(ctx, scanConfig)
	if err != nil {
		pool.Close()
		if client != nil {
			client.Close()
		}
		return nil, nil, err
	}
	store := answers.NewPostgresWithScanPool(pool, scanPool)
	api := httpapi.API{Intake: answers.Intake{Store: store, Rules: rules}, Reviews: store, Sheets: store, Versions: store, Corrections: store, Now: time.Now}
	closeDB := func() {
		if client != nil {
			client.Close()
		}
		scanPool.Close()
		pool.Close()
	}
	if client != nil {
		api.Gate = client
	}
	if endpoint := os.Getenv("S3_ENDPOINT"); endpoint != "" {
		storage, err := s3scans.New(endpoint, os.Getenv("S3_BUCKET"), os.Getenv("AWS_REGION"), os.Getenv("AWS_ACCESS_KEY_ID"), os.Getenv("AWS_SECRET_ACCESS_KEY"))
		if err != nil {
			closeDB()
			return nil, nil, err
		}
		api.Attachments, api.ScanObjects = store, storage
	}
	api.Ready = servicehttp.Ready(pool.Ping)
	internal, err := internalServer(api)
	if err != nil {
		closeDB()
		return nil, nil, err
	}
	mux.HandleFunc("GET /readyz", servicehttp.Ready(pool.Ping))
	api.RegisterPublic(mux)
	return internal, closeDB, nil
}
