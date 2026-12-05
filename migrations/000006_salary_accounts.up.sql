-- Salary Account provisioning (issue 05).
--
-- One dedicated Salary Account per User, provisioned through the
-- PaymentProvider port. The provider reference is unique when present, so an
-- account is never provisioned twice for the same user; a failed attempt has no
-- provider reference yet.

CREATE TABLE salary_accounts (
 user_id TEXT PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
 provider_reference TEXT UNIQUE,
 account_number TEXT NOT NULL DEFAULT '',
 account_name TEXT NOT NULL DEFAULT '',
 bank_name TEXT NOT NULL DEFAULT '',
 status TEXT NOT NULL CHECK (status IN ('pending', 'active', 'failed', 'disabled')),
 failure_reason TEXT NOT NULL DEFAULT '',
 expected_salary_day SMALLINT CHECK (expected_salary_day BETWEEN 1 AND 31),
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
