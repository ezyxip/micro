package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ezyxip/micro/internal/answers"
	"github.com/ezyxip/micro/internal/answers/httpapi"
	"github.com/ezyxip/micro/internal/answers/s3scans"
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

type developmentGate struct {
	tokenDigest [32]byte
	actor       string
	tournament  string
	actions     []string
}

func (gate developmentGate) Authorize(_ context.Context, header, action string, scope answers.GameScope) (string, error) {
	scheme, token, ok := strings.Cut(header, " ")
	digest := sha256.Sum256([]byte(token))
	if !ok || !strings.EqualFold(scheme, "Bearer") || subtle.ConstantTimeCompare(digest[:], gate.tokenDigest[:]) != 1 {
		return "", httpapi.ErrUnauthenticated
	}
	if scope.TournamentID != gate.tournament || !slices.Contains(gate.actions, action) {
		return "", httpapi.ErrForbidden
	}
	return gate.actor, nil
}

func loadGate() (httpapi.Gate, error) {
	token := os.Getenv("ANSWERS_DEV_TOKEN")
	if token == "" {
		return nil, nil
	}
	switch os.Getenv("APP_ENV") {
	case "development", "test":
	default:
		return nil, errors.New("answers development credentials are restricted to development and test")
	}
	actor, tournament := os.Getenv("ANSWERS_DEV_ACTOR"), os.Getenv("ANSWERS_DEV_TOURNAMENT")
	actions := strings.Fields(os.Getenv("ANSWERS_DEV_ACTIONS"))
	if len(token) < 32 || !answers.ValidID(actor) || !answers.ValidID(tournament) || len(actions) == 0 {
		return nil, errors.New("invalid answers development credentials")
	}
	return developmentGate{sha256.Sum256([]byte(token)), actor, tournament, actions}, nil
}

func setupAnswers(ctx context.Context, mux *http.ServeMux) (*http.Server, func(), error) {
	gate, err := loadGate()
	if err != nil {
		return nil, nil, err
	}
	rules, err := loadRules(os.Getenv("ANSWERS_RULES_FILE"))
	if err != nil {
		return nil, nil, err
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		if gate != nil || len(rules) != 0 || os.Getenv("ANSWERS_INTERNAL_ADDR") != "" {
			return nil, nil, errors.New("DATABASE_URL required for answers intake")
		}
		return nil, func() {}, nil
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, nil, errors.New("invalid answers database configuration")
	}
	store := answers.NewPostgres(pool)
	api := httpapi.API{Intake: answers.Intake{Store: store, Rules: rules}, Reviews: store, Sheets: store, Versions: store, Corrections: store, Gate: gate, Now: time.Now}
	if endpoint := os.Getenv("S3_ENDPOINT"); endpoint != "" {
		storage, err := s3scans.New(endpoint, os.Getenv("S3_BUCKET"), os.Getenv("AWS_REGION"), os.Getenv("AWS_ACCESS_KEY_ID"), os.Getenv("AWS_SECRET_ACCESS_KEY"))
		if err != nil {
			pool.Close()
			return nil, nil, err
		}
		api.Attachments, api.ScanObjects = store, storage
	}
	internal, err := internalServer(api)
	if err != nil {
		pool.Close()
		return nil, nil, err
	}
	api.RegisterPublic(mux)
	return internal, pool.Close, nil
}
