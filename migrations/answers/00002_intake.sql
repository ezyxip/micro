-- +goose Up
CREATE TABLE app.answer_sheets (
    id text PRIMARY KEY,
    tournament_id text NOT NULL,
    game_id text NOT NULL,
    team_participation_id text NOT NULL,
    answers jsonb NOT NULL CHECK (jsonb_typeof(answers) = 'array' AND jsonb_array_length(answers) > 0),
    accepted_by text NOT NULL,
    accepted_at timestamptz NOT NULL
);
CREATE INDEX answer_sheets_by_game ON app.answer_sheets (tournament_id, game_id, accepted_at, id);
CREATE TABLE app.submitted_tasks (
    tournament_id text NOT NULL,
    game_id text NOT NULL,
    team_participation_id text NOT NULL,
    task_code text NOT NULL,
    answer_sheet_id text NOT NULL REFERENCES app.answer_sheets(id) ON DELETE CASCADE,
    CONSTRAINT submitted_tasks_unique PRIMARY KEY (tournament_id, game_id, team_participation_id, task_code)
);
CREATE TABLE app.intake_keys (
    tournament_id text NOT NULL,
    idempotency_key text NOT NULL,
    fingerprint bytea NOT NULL CHECK (octet_length(fingerprint) = 32),
    answer_sheet_id text NOT NULL UNIQUE REFERENCES app.answer_sheets(id) ON DELETE CASCADE,
    PRIMARY KEY (tournament_id, idempotency_key)
);

-- +goose Down
DROP TABLE app.intake_keys, app.submitted_tasks, app.answer_sheets;
