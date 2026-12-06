package appeals

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	randv2 "math/rand/v2"
	"net/http"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ezyxip/micro/internal/servicehttp"
)

type delivery struct {
	id, owner string
	body      []byte
	attempts  int
}

type Worker struct {
	store  *Postgres
	client *http.Client
	base   string
}

func NewWorker(store *Postgres, client *http.Client, endpoint string) (*Worker, error) {
	base, err := servicehttp.InternalEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	return &Worker{store: store, client: client, base: base}, nil
}

// Run stops as soon as the process context is cancelled. An interrupted lease expires.
func (w *Worker) Run(ctx context.Context) error {
	for ctx.Err() == nil {
		hadWork, err := w.step(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		if !hadWork {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(250 * time.Millisecond):
			}
		}
	}
	return nil
}

func (w *Worker) step(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	job, err := w.store.claimDelivery(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	result := w.send(ctx, job)
	if ctx.Err() != nil {
		return true, ctx.Err()
	}
	return true, w.store.finishDelivery(ctx, job, result)
}

func (p *Postgres) claimDelivery(ctx context.Context) (delivery, error) {
	job := delivery{owner: rand.Text()}
	err := p.pool.QueryRow(ctx, `WITH next AS (
			SELECT appeal_id FROM app.correction_outbox WHERE status='pending'
			AND available_at<=clock_timestamp() AND (leased_until IS NULL OR leased_until<=clock_timestamp())
			ORDER BY available_at,appeal_id LIMIT 1 FOR UPDATE SKIP LOCKED
		) UPDATE app.correction_outbox o SET lease_owner=$1, leased_until=clock_timestamp()+interval '10 seconds'
		FROM next WHERE o.appeal_id=next.appeal_id RETURNING o.appeal_id,o.payload,o.attempts`, job.owner).
		Scan(&job.id, &job.body, &job.attempts)
	return job, err
}

type deliveryResult struct {
	delivered bool
	retry     bool
	code      string
}

func (p *Postgres) finishDelivery(ctx context.Context, job delivery, result deliveryResult) error {
	status := "failed"
	var delay int
	switch {
	case result.delivered:
		status = "delivered"
	case result.retry && job.attempts+1 < 10:
		status = "pending"
		delay = retryDelay(job.attempts)
	}
	// A worker can finish only its live lease. Expiration leaves the job eligible for another worker.
	_, err := p.pool.Exec(ctx, `UPDATE app.correction_outbox
        SET status=$3,attempts=attempts+1,last_error=nullif($4,''),
        available_at=clock_timestamp()+$5::integer*interval '1 second',leased_until=NULL,lease_owner=NULL
        WHERE appeal_id=$1 AND lease_owner=$2 AND leased_until>clock_timestamp()`,
		job.id, job.owner, status, result.code, delay)
	return err
}

func retryDelay(failures int) int {
	base := min(60, 1<<min(failures, 6))
	return min(60, base+randv2.IntN(base/4+1))
}

func (w *Worker) send(ctx context.Context, job delivery) deliveryResult {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// JSONB rewrites whitespace. Compact the stored v1 envelope before replay.
	var payload bytes.Buffer
	if err := json.Compact(&payload, job.body); err != nil {
		return deliveryResult{code: "invalid_payload"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, w.base+"/internal/v1/appeal-corrections/"+url.PathEscape(job.id), &payload)
	if err != nil {
		return deliveryResult{code: "invalid_request"}
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := w.client.Do(req)
	if err != nil {
		return deliveryResult{retry: true, code: "transport"}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusOK {
		var result struct {
			AppealID       string `json:"appealId"`
			CheckVersionID string `json:"checkVersionId"`
		}
		if err := servicehttp.ReadJSON(resp.Body, &result, 16<<10); err != nil || result.AppealID != job.id || !ValidID(result.CheckVersionID) {
			return deliveryResult{retry: true, code: "invalid_response"}
		}
		return deliveryResult{delivered: true}
	}
	code := fmt.Sprintf("http_%d", resp.StatusCode)
	if resp.StatusCode == http.StatusConflict {
		var problem struct {
			Code string `json:"code"`
		}
		if err := servicehttp.ReadJSON(resp.Body, &problem, 16<<10); err == nil {
			switch problem.Code {
			case "check_conflict", "idempotency_conflict":
				code += ":" + problem.Code
			}
		}
	}
	return deliveryResult{retry: resp.StatusCode == 429 || resp.StatusCode >= 500, code: code}
}

// RetryCorrection requeues a failed command with an audit entry and its original key.
func (p *Postgres) RetryCorrection(ctx context.Context, id, operator, reason string) error {
	if !ValidID(id) || !ValidID(operator) || reason == "" || len(reason) > 1024 {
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
