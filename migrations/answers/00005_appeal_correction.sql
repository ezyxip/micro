-- +goose Up
ALTER TABLE app.check_versions ADD COLUMN appeal_id text UNIQUE;
CREATE TABLE app.appeal_corrections (
    appeal_id text PRIMARY KEY REFERENCES app.check_versions(appeal_id) ON DELETE CASCADE,
    fingerprint bytea NOT NULL CHECK (octet_length(fingerprint) = 32)
);
-- +goose Down
DROP TABLE app.appeal_corrections;
ALTER TABLE app.check_versions DROP COLUMN appeal_id;
