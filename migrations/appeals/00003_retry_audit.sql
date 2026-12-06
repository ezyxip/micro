-- +goose Up
CREATE TABLE app.correction_retry_audit (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    appeal_id text NOT NULL REFERENCES app.appeals(id) ON DELETE CASCADE,
    operator_id text NOT NULL,
    reason text NOT NULL,
    prior_error text,
    occurred_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
-- +goose Down
DROP TABLE app.correction_retry_audit;
