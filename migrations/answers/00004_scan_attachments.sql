-- +goose Up
CREATE TABLE app.answer_sheet_attachments (
    id text PRIMARY KEY,
    answer_sheet_id text NOT NULL REFERENCES app.answer_sheets(id),
    content_type text NOT NULL CHECK (content_type IN ('application/pdf','image/jpeg','image/png')),
    size_bytes bigint CHECK (size_bytes BETWEEN 1 AND 20971520),
    cleanup_pending boolean NOT NULL DEFAULT false,
    uploaded_by text NOT NULL,
    uploaded_at timestamptz NOT NULL,
    UNIQUE (answer_sheet_id, id)
);
-- +goose Down
DROP TABLE app.answer_sheet_attachments;
