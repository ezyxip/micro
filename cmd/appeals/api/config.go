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

	"github.com/ezyxip/micro/internal/appeals"
	"github.com/ezyxip/micro/internal/appeals/httpapi"
)

type windows map[[2]string][2]time.Time

func (w windows) Open(_ context.Context, tournament, game string, now time.Time) (bool, error) {
	bounds := w[[2]string{tournament, game}]
	return !now.Before(bounds[0]) && now.Before(bounds[1]), nil
}

type versions map[[3]string]string

func (v versions) GameForVersion(_ context.Context, scope appeals.Scope, id string) (string, error) {
	game, ok := v[[3]string{scope.TournamentID, scope.TeamParticipationID, id}]
	if !ok {
		return "", appeals.ErrNotFound
	}
	return game, nil
}

type devGate struct {
	digest                  [32]byte
	tournament, team, actor string
	actions                 []string
}

func (g devGate) Authorize(_ context.Context, header, action string, scope appeals.Scope) (string, error) {
	scheme, token, ok := strings.Cut(header, " ")
	digest := sha256.Sum256([]byte(token))
	if !ok || !strings.EqualFold(scheme, "Bearer") || subtle.ConstantTimeCompare(digest[:], g.digest[:]) != 1 {
		return "", httpapi.ErrUnauthenticated
	}
	if scope.TournamentID != g.tournament || !slices.Contains(g.actions, action) ||
		(action == "appeal:create" && scope.TeamParticipationID != g.team) ||
		(action == "appeal:read" && g.team != "" && scope.TeamParticipationID != g.team) {
		return "", httpapi.ErrForbidden
	}
	return g.actor, nil
}

func loadConfig(path string) (windows, versions, error) {
	w, v := make(windows), make(versions)
	if path == "" {
		return w, v, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, errors.New("cannot read appeals rules")
	}
	var config struct {
		Windows []struct {
			TournamentID string    `json:"tournamentId"`
			GameID       string    `json:"gameId"`
			OpensAt      time.Time `json:"opensAt"`
			ClosesAt     time.Time `json:"closesAt"`
		} `json:"windows"`
		Versions []struct {
			appeals.Scope
			ID     string `json:"checkVersionId"`
			GameID string `json:"gameId"`
		} `json:"versions"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, nil, errors.New("invalid appeals rules JSON")
	}
	for _, item := range config.Windows {
		key := [2]string{item.TournamentID, item.GameID}
		_, duplicate := w[key]
		if duplicate || !appeals.ValidID(item.TournamentID) || !appeals.ValidID(item.GameID) || item.OpensAt.IsZero() || !item.OpensAt.Before(item.ClosesAt) {
			return nil, nil, errors.New("invalid appeals window")
		}
		w[key] = [2]time.Time{item.OpensAt, item.ClosesAt}
	}
	for _, item := range config.Versions {
		key := [3]string{item.TournamentID, item.TeamParticipationID, item.ID}
		_, duplicate := v[key]
		if duplicate || !appeals.ValidID(item.TournamentID) || !appeals.ValidID(item.TeamParticipationID) || !appeals.ValidID(item.ID) || !appeals.ValidID(item.GameID) {
			return nil, nil, errors.New("invalid check-version fixture")
		}
		v[key] = item.GameID
	}
	return w, v, nil
}

func loadGate() (httpapi.Gate, error) {
	token := os.Getenv("APPEALS_DEV_TOKEN")
	if token == "" {
		return nil, nil
	}
	env := os.Getenv("APP_ENV")
	if env != "development" && env != "test" {
		return nil, errors.New("appeals fixtures require development or test")
	}
	actor, tournament, team := os.Getenv("APPEALS_DEV_ACTOR"), os.Getenv("APPEALS_DEV_TOURNAMENT"), os.Getenv("APPEALS_DEV_TEAM")
	actions := strings.Fields(os.Getenv("APPEALS_DEV_ACTIONS"))
	if len(token) < 32 || !appeals.ValidID(actor) || !appeals.ValidID(tournament) || len(actions) == 0 ||
		(slices.Contains(actions, "appeal:create") && !appeals.ValidID(team)) {
		return nil, errors.New("invalid appeals dev credentials")
	}
	return devGate{sha256.Sum256([]byte(token)), tournament, team, actor, actions}, nil
}

func setupAppeals(ctx context.Context, mux *http.ServeMux) (func(), error) {
	gate, err := loadGate()
	if err != nil {
		return nil, err
	}
	w, v, err := loadConfig(os.Getenv("APPEALS_RULES_FILE"))
	if err != nil {
		return nil, err
	}
	env := os.Getenv("APP_ENV")
	if len(v) > 0 && env != "development" && env != "test" {
		return nil, errors.New("check-version fixtures require development or test")
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		if gate != nil || len(w) > 0 || len(v) > 0 {
			return nil, errors.New("DATABASE_URL required")
		}
		return func() {}, nil
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, errors.New("invalid appeals database settings")
	}
	store := appeals.NewPostgres(pool)
	api := httpapi.API{Intake: appeals.Intake{Store: store, Versions: v, Window: w}, Decisions: store, Views: store, Gate: gate, Now: time.Now}
	api.Register(mux)
	return pool.Close, nil
}
