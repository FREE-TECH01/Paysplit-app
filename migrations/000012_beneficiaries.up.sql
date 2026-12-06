-- Beneficiaries (issue 09).
--
-- A Beneficiary is a User's payment recipient. The account number is stored
-- only as AES-256-GCM ciphertext (spec §17); the masked display value and the
-- provider-resolved account name are kept alongside it. Soft-delete only.

CREATE TABLE beneficiaries (
 id TEXT PRIMARY KEY,
 user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
 name TEXT NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
 category TEXT NOT NULL DEFAULT '',
 bank_code TEXT NOT NULL,
 bank_name TEXT NOT NULL DEFAULT '',
 account_number_enc BYTEA NOT NULL,
 account_number_masked TEXT NOT NULL,
 account_name TEXT NOT NULL DEFAULT '',
 narration TEXT NOT NULL DEFAULT '',
 status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'deleted')),
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX beneficiaries_user_id_idx ON beneficiaries (user_id);
