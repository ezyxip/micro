-- +goose Up
CREATE TABLE app.check_versions (
    id text PRIMARY KEY,
    answer_sheet_id text NOT NULL REFERENCES app.answer_sheets(id) ON DELETE CASCADE,
    revision bigint NOT NULL CHECK (revision > 0),
    previous_version_id text,
    findings jsonb NOT NULL CHECK (jsonb_typeof(findings) = 'array' AND jsonb_array_length(findings) > 0),
    author_id text NOT NULL,
    reason text NOT NULL,
    recorded_at timestamptz NOT NULL,
    UNIQUE (answer_sheet_id, revision),
    UNIQUE (answer_sheet_id, id),
    FOREIGN KEY (answer_sheet_id, previous_version_id)
        REFERENCES app.check_versions(answer_sheet_id,id),
    CHECK ((revision=1 AND previous_version_id IS NULL) OR
           (revision>1 AND previous_version_id IS NOT NULL AND reason<>''))
);
CREATE TABLE app.check_outbox (
    event_id text PRIMARY KEY,
    check_version_id text NOT NULL UNIQUE REFERENCES app.check_versions(id) ON DELETE CASCADE,
    payload jsonb NOT NULL,
    occurred_at timestamptz NOT NULL
);

-- +goose Down
DROP TABLE app.check_outbox, app.check_versions;
