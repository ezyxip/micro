package access

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Postgres struct {
	pool *pgxpool.Pool
}

func NewPostgres(pool *pgxpool.Pool) *Postgres {
	return &Postgres{pool: pool}
}

func (p *Postgres) Read(ctx context.Context, tournamentID string) (*Tournament, error) {
	return loadTournament(ctx, p.pool, tournamentID)
}

// Update serializes writers per tournament before reading existing roles.
// The callback must only mutate the supplied aggregate and must not perform I/O.
func (p *Postgres) Update(ctx context.Context, tournamentID string, mutate func(*Tournament) error) error {
	return p.update(ctx, tournamentID, mutate, nil)
}

func (p *Postgres) update(ctx context.Context, tournamentID string, mutate func(*Tournament) error, audit *AuditRecord) error {
	if !validID(tournamentID) {
		return ErrInvalidInput
	}
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO app.access_tournament(id) VALUES ($1) ON CONFLICT DO NOTHING", tournamentID); err != nil {
			return fmt.Errorf("ensure tournament lock: %w", err)
		}
		var locked string
		if err := tx.QueryRow(ctx, "SELECT id FROM app.access_tournament WHERE id=$1 FOR UPDATE", tournamentID).Scan(&locked); err != nil {
			return fmt.Errorf("lock tournament: %w", err)
		}
		tournament, err := loadTournament(ctx, tx, tournamentID)
		if err != nil {
			return err
		}
		if err := mutate(tournament); err != nil {
			return err
		}
		if tournament.changed {
			if err := storeTournament(ctx, tx, tournament); err != nil {
				return err
			}
		}
		if audit != nil {
			if !tournament.changed {
				audit.Result = "no_change"
			}
			return insertAudit(ctx, tx, tournamentID, *audit)
		}
		return nil
	})
}

type queryer interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func loadTournament(ctx context.Context, db queryer, id string) (*Tournament, error) {
	tournament, err := NewTournament(id)
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(ctx, `
		SELECT user_id, role, NULL::text AS participation_id FROM app.committee_role WHERE tournament_id=$1
		UNION ALL
		SELECT user_id, NULL::text AS role, participation_id FROM app.team_leader WHERE tournament_id=$1`, id)
	if err != nil {
		return nil, fmt.Errorf("read tournament permissions: %w", err)
	}
	var userID string
	var role, participationID *string
	_, err = pgx.ForEachRow(rows, []any{&userID, &role, &participationID}, func() error {
		if participationID != nil {
			tournament.leaders[*participationID] = userID
			return nil
		}
		roles := tournament.members[userID]
		if roles == nil {
			roles = make(map[Role]struct{})
			tournament.members[userID] = roles
		}
		roles[Role(*role)] = struct{}{}
		return nil
	})
	return tournament, err
}

func storeTournament(ctx context.Context, tx pgx.Tx, t *Tournament) error {
	if _, err := tx.Exec(ctx, "DELETE FROM app.committee_member WHERE tournament_id=$1", t.id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "DELETE FROM app.team_leader WHERE tournament_id=$1", t.id); err != nil {
		return err
	}
	var members, roles, leaders [][]any
	for userID, membership := range t.members {
		members = append(members, []any{t.id, userID})
		for role := range membership {
			roles = append(roles, []any{t.id, userID, string(role)})
		}
	}
	for participationID, userID := range t.leaders {
		leaders = append(leaders, []any{t.id, participationID, userID})
	}
	_, membersErr := tx.CopyFrom(ctx, pgx.Identifier{"app", "committee_member"}, []string{"tournament_id", "user_id"}, pgx.CopyFromRows(members))
	if membersErr != nil {
		return membersErr
	}
	_, rolesErr := tx.CopyFrom(ctx, pgx.Identifier{"app", "committee_role"}, []string{"tournament_id", "user_id", "role"}, pgx.CopyFromRows(roles))
	if rolesErr != nil {
		return rolesErr
	}
	_, leadersErr := tx.CopyFrom(ctx, pgx.Identifier{"app", "team_leader"}, []string{"tournament_id", "participation_id", "user_id"}, pgx.CopyFromRows(leaders))
	return leadersErr
}
