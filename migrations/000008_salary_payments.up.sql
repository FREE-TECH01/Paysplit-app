-- Salary Payment ingestion (issue 06).
--
-- A Salary Payment is the idempotency unit for automatic execution (ADR 0003):
-- the unique pair of provider and provider reference is what stops a duplicate
-- credit. The Pay Cycle is a display month and never triggers execution.

CREATE TABLE salary_payments (
 id TEXT PRIMARY KEY,
 -- Restricted, not cascaded: a Salary Payment has a matching Posting in the
 -- append-only Ledger, so removing the User must not remove the money record
 -- while the Ledger keeps crediting it (ADR 0006).
 user_id TEXT NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
 provider TEXT NOT NULL,
 provider_reference TEXT NOT NULL,
 pay_cycle TEXT NOT NULL CHECK (pay_cycle ~ '^[0-9]{4}-(0[1-9]|1[0-2])$'),
 amount_minor BIGINT NOT NULL CHECK (amount_minor > 0),
 allocated_minor BIGINT NOT NULL DEFAULT 0 CHECK (allocated_minor >= 0),
 remaining_minor BIGINT NOT NULL DEFAULT 0 CHECK (remaining_minor >= 0),
 currency TEXT NOT NULL DEFAULT 'NGN',
 occurred_at TIMESTAMPTZ NOT NULL,
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 CONSTRAINT salary_payments_reconcile CHECK (allocated_minor + remaining_minor = amount_minor),
 CONSTRAINT salary_payments_provider_reference_unique UNIQUE (provider, provider_reference)
);

CREATE INDEX salary_payments_user_id_idx ON salary_payments (user_id);
CREATE INDEX salary_payments_pay_cycle_idx ON salary_payments (pay_cycle);

-- One Salary Payment is recorded exactly once, guarded by the provider event
-- that carried it. The event identity is scoped to its provider, so two
-- providers that emit the same event ID string cannot collide.
CREATE TABLE salary_payment_events (
 provider TEXT NOT NULL,
 event_id TEXT NOT NULL,
 salary_payment_id TEXT NOT NULL REFERENCES salary_payments (id) ON DELETE CASCADE,
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 PRIMARY KEY (provider, event_id)
);
