package appeals

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

type View struct {
	Appeal
	Decision  *Decision `json:"decision,omitempty"`
	Execution string    `json:"executionStatus,omitempty"`
}

func (p *Postgres) List(ctx context.Context, scope Scope, status Status, after string) ([]Appeal, error) {
	rows, err := p.pool.Query(ctx, "SELECT "+appealColumns+` FROM app.appeals
		WHERE tournament_id=$1 AND ($2='' OR team_participation_id=$2)
		AND ($3='' OR status=$3)
        AND ($4='' OR (submitted_at,id) > (
            SELECT submitted_at,id FROM app.appeals WHERE id=$4 AND tournament_id=$1 AND ($2='' OR team_participation_id=$2)
        ))
        ORDER BY submitted_at,id LIMIT 50`,
		scope.TournamentID, scope.TeamParticipationID, status, after)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows(make([]Appeal, 0), rows, func(row pgx.CollectableRow) (Appeal, error) {
		var a Appeal
		err := row.Scan(appealTargets(&a)...)
		a.SubmittedAt = a.SubmittedAt.UTC()
		return a, err
	})
}

func (p *Postgres) View(ctx context.Context, scope Scope, id string) (View, error) {
	var view View
	var delivery string
	err := p.pool.QueryRow(ctx, `SELECT a.id,a.tournament_id,a.game_id,a.team_participation_id,
		a.contested_version_id,a.reason,a.submitted_by,a.submitted_at,a.status,d.decision,coalesce(o.status,'')
		FROM app.appeals a LEFT JOIN app.appeal_decisions d ON d.appeal_id=a.id
		LEFT JOIN app.correction_outbox o ON o.appeal_id=a.id
		WHERE a.tournament_id=$1 AND a.id=$2 AND ($3='' OR a.team_participation_id=$3)`,
		scope.TournamentID, id, scope.TeamParticipationID).
		Scan(append(appealTargets(&view.Appeal), &view.Decision, &delivery)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return View{}, ErrNotFound
	}
	if err != nil {
		return View{}, err
	}
	view.SubmittedAt = view.SubmittedAt.UTC()
	switch {
	case view.Status == Rejected:
		view.Execution = "rejected"
	case delivery == "delivered":
		view.Execution = "correction_applied"
	case delivery == "failed":
		view.Execution = "correction_failed"
	case view.Status == Upheld:
		view.Execution = "pending_correction"
	}
	return view, nil
}
