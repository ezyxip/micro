-- +goose Up
ALTER TABLE app.answer_sheet_attachments ADD COLUMN IF NOT EXISTS cleanup_pending boolean NOT NULL DEFAULT false;

-- +goose Down
-- Preserve recorded cleanup state when reverting the application.
SELECT 1;
