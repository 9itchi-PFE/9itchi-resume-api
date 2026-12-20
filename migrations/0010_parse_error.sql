-- +goose Up
-- Why an uploaded CV could not be read, set with parse_status = 'failed' and cleared on any other status. A code,
-- never CV text: extract_no_text, extract_unreadable, text_garbled, ai_unavailable, ai_no_cv_content, ai_rejected,
-- encode_failed, store_failed. When the page-reading fallback ran too and failed, "<first reason>><fallback reason>".
ALTER TABLE resumes ADD COLUMN parse_error text;

-- +goose Down
ALTER TABLE resumes DROP COLUMN parse_error;
