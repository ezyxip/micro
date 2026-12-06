package appeals

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
)

// RetryCorrection requeues a failed command with an audit entry and its original key.
func (p *Postgres) RetryCorrection(ctx context.Context, id, operator, reason string) error {
	if !ValidID(id) || !ValidID(operator) || reason == "" || len(reason) > 1024 || !utf8.ValidString(reason) || strings.ContainsRune(reason, 0) {
		return ErrInvalid
	}
	tag, err := p.pool.Exec(ctx, `WITH previous AS (
        SELECT appeal_id,last_error FROM app.correction_outbox WHERE appeal_id=$1 AND status='failed' FOR UPDATE
    ), requeued AS (
        UPDATE app.correction_outbox o SET status='pending',attempts=0,available_at=clock_timestamp(),
        leased_until=NULL,lease_owner=NULL,last_error=NULL FROM previous p WHERE o.appeal_id=p.appeal_id
        RETURNING o.appeal_id,p.last_error
    )
    INSERT INTO app.correction_retry_audit(appeal_id,operator_id,reason,prior_error)
    SELECT appeal_id,$2,$3,last_error FROM requeued`, id, operator, reason)
	if err != nil {
		return fmt.Errorf("requeue failed correction: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	return nil
}
