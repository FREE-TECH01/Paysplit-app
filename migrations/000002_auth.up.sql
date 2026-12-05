-- Account registration and session authentication (issue 02).
--
-- users: one row per User; email is stored lowercased with a unique constraint.
-- email_verification_tokens: hashed, expiring, single-use tokens.
-- sessions: one row per login session; the refresh token is stored only as a
--   SHA-256 hash, with the previous hash retained to detect token reuse.
-- outbox: transactional email outbox; registration writes the verification
--   email here in the same transaction as the User row.
-- security_alerts: records such as refresh-token reuse.

CREATE TABLE users (
 id TEXT PRIMARY KEY,
 first_name TEXT NOT NULL CHECK (char_length(first_name) BETWEEN 1 AND 100),
 last_name TEXT NOT NULL CHECK (char_length(last_name) BETWEEN 1 AND 100),
 email TEXT NOT NULL UNIQUE CHECK (char_length(email) BETWEEN 3 AND 254),
 password_hash TEXT NOT NULL,
 email_verified_at TIMESTAMPTZ,
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE email_verification_tokens (
 id TEXT PRIMARY KEY,
 user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
 token_hash TEXT NOT NULL UNIQUE,
 expires_at TIMESTAMPTZ NOT NULL,
 used_at TIMESTAMPTZ,
 created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX email_verification_tokens_user_id_idx ON email_verification_tokens (user_id);

CREATE TABLE sessions (
 id TEXT PRIMARY KEY,
 user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
 refresh_token_hash TEXT NOT NULL UNIQUE,
 previous_refresh_token_hash TEXT,
 expires_at TIMESTAMPTZ NOT NULL,
 revoked_at TIMESTAMPTZ,
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 last_used_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX sessions_user_id_idx ON sessions (user_id);

CREATE TABLE outbox (
 id TEXT PRIMARY KEY,
 type TEXT NOT NULL,
 recipient TEXT NOT NULL,
 payload JSONB NOT NULL,
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 sent_at TIMESTAMPTZ
);
CREATE INDEX outbox_unsent_idx ON outbox (created_at) WHERE sent_at IS NULL;

CREATE TABLE security_alerts (
 id TEXT PRIMARY KEY,
 user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
 type TEXT NOT NULL,
 detail TEXT NOT NULL DEFAULT '',
 created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX security_alerts_user_id_idx ON security_alerts (user_id);
