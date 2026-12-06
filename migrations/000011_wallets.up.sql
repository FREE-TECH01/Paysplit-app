-- Wallets and Wallet Return (issue 08).
--
-- A Wallet is a User's earmark for allocated funds. It is soft-delete only and
-- its balance is derived from Ledger Postings (ADR 0006): there is no balance
-- column here to drift. The unique partial index keeps active names unique per
-- User while freed names can be reused after a soft-delete.

CREATE TABLE wallets (
 id TEXT PRIMARY KEY,
 user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
 name TEXT NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
 category TEXT NOT NULL DEFAULT '',
 target TEXT NOT NULL DEFAULT '',
 description TEXT NOT NULL DEFAULT '',
 status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'deleted')),
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX wallets_active_name_idx ON wallets (user_id, name) WHERE status = 'active';
CREATE INDEX wallets_user_id_idx ON wallets (user_id);

-- Wallet Return is the internal Ledger move of a Wallet balance back to the
-- Salary Account. The unique User and idempotency key pair is the database
-- backstop behind the endpoint's Idempotency-Key middleware.
CREATE TABLE wallet_returns (
 id TEXT PRIMARY KEY,
 user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
 wallet_id TEXT NOT NULL REFERENCES wallets (id),
 amount_minor BIGINT NOT NULL CHECK (amount_minor > 0),
 status TEXT NOT NULL DEFAULT 'completed' CHECK (status IN ('completed')),
 idempotency_key TEXT NOT NULL,
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 UNIQUE (user_id, idempotency_key)
);

CREATE INDEX wallet_returns_wallet_id_idx ON wallet_returns (wallet_id);