package appeals

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	randv2 "math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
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
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Path != "" && u.Path != "/") {
		return nil, errors.New("invalid answers delivery endpoint")
	}
	return &Worker{store: store, client: client, base: strings.TrimRight(endpoint, "/")}, nil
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
	job := delivery{owner: rand.Text()}
	err := w.store.pool.QueryRow(ctx, `WITH next AS (
			SELECT appeal_id FROM app.correction_outbox WHERE status='pending'
			AND available_at<=clock_timestamp() AND (leased_until IS NULL OR leased_until<=clock_timestamp())
			ORDER BY available_at,appeal_id LIMIT 1 FOR UPDATE SKIP LOCKED
		) UPDATE app.correction_outbox o SET lease_owner=$1, leased_until=clock_timestamp()+interval '10 seconds'
		FROM next WHERE o.appeal_id=next.appeal_id RETURNING o.appeal_id,o.payload,o.attempts`, job.owner).
		Scan(&job.id, &job.body, &job.attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	delivered, retry, code := w.send(ctx, job)
	if ctx.Err() != nil {
		return true, ctx.Err()
	}

	status := "failed"
	var delay int
	switch {
	case delivered:
		status = "delivered"
	case retry && job.attempts+1 < 10:
		status = "pending"
		delay = retryDelay(job.attempts)
	}
	_, err = w.store.pool.Exec(ctx, `UPDATE app.correction_outbox
		SET status=$3,attempts=attempts+1,last_error=nullif($4,''),
			available_at=clock_timestamp()+$5::integer*interval '1 second',leased_until=NULL,lease_owner=NULL
		WHERE appeal_id=$1 AND lease_owner=$2`, job.id, job.owner, status, code, delay)
	return true, err
}

func retryDelay(failures int) int {
	base := min(60, 1<<min(failures, 6))
	return min(60, base+randv2.IntN(base/4+1))
}

func (w *Worker) send(ctx context.Context, job delivery) (delivered, retry bool, code string) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, w.base+"/internal/v1/appeal-corrections/"+url.PathEscape(job.id), bytes.NewReader(job.body))
	if err != nil {
		return false, false, "invalid_request"
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := w.client.Do(req)
	if err != nil {
		return false, true, "transport"
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == 200:
		var result struct {
			AppealID       string
			CheckVersionID string
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 16384)).Decode(&result); err != nil ||
			result.AppealID != job.id || !ValidID(result.CheckVersionID) {
			return false, true, "invalid_response"
		}
		return true, false, ""
	case resp.StatusCode == 429 || resp.StatusCode >= 500:
		return false, true, "temporary_response"
	default:
		return false, false, "permanent_response"
	}
}
