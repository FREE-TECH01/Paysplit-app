-- Keep every rotated refresh token hash so replay of a token older than one
-- rotation still revokes the session and raises a security alert. Distinguish
-- resend-superseded verification tokens from consumed ones.
CREATE TABLE session_refresh_token_history (
 session_id TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
 token_hash TEXT NOT NULL UNIQUE,
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 PRIMARY KEY (session_id, token_hash)
);

ALTER TABLE email_verification_tokens ADD COLUMN superseded_at TIMESTAMPTZ;
