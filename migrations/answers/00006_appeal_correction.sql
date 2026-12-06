-- +goose Up
-- Version 5 in earlier development builds was the appeal migration.
ALTER TABLE app.answer_sheet_attachments ADD COLUMN IF NOT EXISTS cleanup_pending boolean NOT NULL DEFAULT false;
ALTER TABLE app.check_versions ADD COLUMN IF NOT EXISTS appeal_id text UNIQUE;
CREATE TABLE IF NOT EXISTS app.appeal_corrections (
    appeal_id text PRIMARY KEY REFERENCES app.check_versions(appeal_id) ON DELETE CASCADE,
    fingerprint bytea NOT NULL CHECK (octet_length(fingerprint) = 32)
);
-- +goose Down
DROP TABLE app.appeal_corrections;
ALTER TABLE app.check_versions DROP COLUMN appeal_id;
