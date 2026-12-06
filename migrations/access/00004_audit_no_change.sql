-- +goose Up
ALTER TABLE app.technical_audit DROP CONSTRAINT technical_audit_result_check;
ALTER TABLE app.technical_audit ADD CONSTRAINT technical_audit_result_check CHECK (result IN ('success', 'no_change', 'denied'));

-- +goose Down
-- Keep the expanded constraint so historical no_change entries remain intact.
SELECT 1;
