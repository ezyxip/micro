-- +goose Up
CREATE TABLE app.technical_audit (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    occurred_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    actor_id text NOT NULL,
    tournament_id text NOT NULL,
    object_type text NOT NULL,
    object_id text NOT NULL,
    action text NOT NULL,
    target_user_id text NOT NULL DEFAULT '',
    role text NOT NULL DEFAULT '',
    reason text NOT NULL,
    result text NOT NULL CHECK (result IN ('success', 'denied'))
);
CREATE INDEX technical_audit_tournament_id_idx ON app.technical_audit (tournament_id, id DESC);

-- +goose Down
DROP TABLE app.technical_audit;
