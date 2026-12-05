ALTER TABLE email_verification_tokens DROP COLUMN IF EXISTS superseded_at;
DROP TABLE IF EXISTS session_refresh_token_history;
