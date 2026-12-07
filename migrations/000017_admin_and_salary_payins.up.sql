-- Admin and Salary Pay-in (issue 16, spec §14).
--
-- users.role separates the single seeded admin account from customer accounts.
-- There is no admin self-signup: the admin is created from environment
-- configuration at startup.
ALTER TABLE users
 ADD COLUMN role TEXT NOT NULL DEFAULT 'user'
  CHECK (role IN ('user', 'admin'));

CREATE INDEX users_role_idx ON users (role);

-- A Salary Pay-in is the Admin's intent to credit a User's Salary Account.
-- The provider reference is the idempotency unit shared with the Salary Payment:
-- the signed charge.success webhook carrying that reference is what confirms
-- the intent and creates the payment (spec §14).
CREATE TABLE salary_payins (
 id TEXT PRIMARY KEY,
 admin_id TEXT NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
 user_id TEXT NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
 amount_minor BIGINT NOT NULL CHECK (amount_minor > 0),
 currency TEXT NOT NULL DEFAULT 'NGN',
 status TEXT NOT NULL DEFAULT 'pending'
  CHECK (status IN ('pending', 'confirmed', 'failed')),
 provider TEXT NOT NULL,
 provider_reference TEXT NOT NULL UNIQUE,
 -- The prefilled demo-bank link returned when no adapter can start the credit
 -- automatically. Empty after confirmation.
 demo_bank_url TEXT NOT NULL DEFAULT '',
 -- Set when the credit was simulated by the documented test-only fallback.
 test_mode BOOLEAN NOT NULL DEFAULT false,
 salary_payment_id TEXT REFERENCES salary_payments (id) ON DELETE RESTRICT,
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 confirmed_at TIMESTAMPTZ
);

CREATE INDEX salary_payins_user_id_idx ON salary_payins (user_id);
CREATE INDEX salary_payins_status_idx ON salary_payins (status);
CREATE INDEX salary_payins_admin_id_idx ON salary_payins (admin_id);

-- One row per admin action: actor, action, resource, redacted diff, and
-- request metadata (spec §17). Request bodies are never stored, so passwords
-- and identifiers cannot leak through the audit trail.
CREATE TABLE audit_logs (
 id TEXT PRIMARY KEY,
 actor_id TEXT REFERENCES users (id) ON DELETE SET NULL,
 actor_role TEXT NOT NULL DEFAULT '',
 action TEXT NOT NULL,
 resource TEXT NOT NULL DEFAULT '',
 diff JSONB NOT NULL DEFAULT '{}'::jsonb,
 ip TEXT NOT NULL DEFAULT '',
 user_agent TEXT NOT NULL DEFAULT '',
 request_id TEXT NOT NULL DEFAULT '',
 created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX audit_logs_actor_idx ON audit_logs (actor_id);
CREATE INDEX audit_logs_created_at_idx ON audit_logs (created_at);
