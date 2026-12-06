-- +goose Up
CREATE TABLE app.appeals (
    id text PRIMARY KEY,
    tournament_id text NOT NULL,
    game_id text NOT NULL,
    team_participation_id text NOT NULL,
    contested_version_id text NOT NULL,
    reason text NOT NULL,
    submitted_by text NOT NULL,
    submitted_at timestamptz NOT NULL,
    status text NOT NULL CHECK (status IN ('submitted','upheld','rejected')),
    idempotency_key text NOT NULL,
    fingerprint bytea NOT NULL CHECK (octet_length(fingerprint)=32),
    UNIQUE (tournament_id, idempotency_key),
    CONSTRAINT appeal_per_version UNIQUE (tournament_id, team_participation_id, contested_version_id)
);
CREATE TABLE app.appeal_decisions (
    appeal_id text PRIMARY KEY REFERENCES app.appeals(id) ON DELETE CASCADE,
    resolution text NOT NULL CHECK (resolution IN ('upheld','rejected')),
    decision jsonb NOT NULL,
    decided_at timestamptz NOT NULL
);
CREATE TABLE app.correction_outbox (
    appeal_id text PRIMARY KEY REFERENCES app.appeal_decisions(appeal_id) ON DELETE CASCADE,
    payload jsonb NOT NULL,
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','delivered','failed')),
    attempts integer NOT NULL DEFAULT 0,
    available_at timestamptz NOT NULL,
    leased_until timestamptz,
    lease_owner text,
    last_error text
);
CREATE INDEX correction_outbox_pending ON app.correction_outbox (available_at,appeal_id) WHERE status='pending';

-- +goose Down
DROP TABLE app.correction_outbox, app.appeal_decisions, app.appeals;
