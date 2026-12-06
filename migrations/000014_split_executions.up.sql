-- Split Execution: one processing run of active Split Rules against
-- exactly one Salary Payment (issue 11, ADR 0007).
--
-- One automatic execution per Salary Payment is enforced by a partial
-- unique index; manual Run Now executions (issue 13) are separate rows.

CREATE TABLE split_executions (
 id TEXT PRIMARY KEY,
 salary_payment_id TEXT NOT NULL REFERENCES salary_payments (id) ON DELETE RESTRICT,
 user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
 trigger_kind TEXT NOT NULL CHECK (trigger_kind IN ('automatic', 'manual')),
 base_amount_minor BIGINT NOT NULL CHECK (base_amount_minor >= 0),
 currency TEXT NOT NULL DEFAULT 'NGN',
 status TEXT NOT NULL CHECK (status IN ('pending', 'successful', 'partially_completed', 'failed')),
 failure_reason TEXT NOT NULL DEFAULT '',
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX split_executions_user_id_idx ON split_executions (user_id);
CREATE INDEX split_executions_salary_payment_idx ON split_executions (salary_payment_id);

-- One automatic Split Execution per Salary Payment (spec §6). Manual
-- executions against the same payment are allowed (ADR 0007).
CREATE UNIQUE INDEX split_executions_one_automatic_idx
 ON split_executions (salary_payment_id)
 WHERE trigger_kind = 'automatic';

-- An Allocation snapshots the rule's name, method, value, priority, and
-- Destination so history is stable after a rule changes (story 68).
CREATE TABLE allocations (
 id TEXT PRIMARY KEY,
 split_execution_id TEXT NOT NULL REFERENCES split_executions (id) ON DELETE CASCADE,
 split_rule_id TEXT NOT NULL REFERENCES split_rules (id) ON DELETE RESTRICT,
 user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
 ordinal INT NOT NULL CHECK (ordinal > 0),
 rule_name TEXT NOT NULL,
 destination_type TEXT NOT NULL CHECK (destination_type IN ('wallet', 'beneficiary')),
 destination_id TEXT NOT NULL,
 method TEXT NOT NULL CHECK (method IN ('fixed', 'percentage')),
 fixed_minor BIGINT CHECK (fixed_minor IS NULL OR fixed_minor > 0),
 basis_points INT CHECK (basis_points IS NULL OR (basis_points BETWEEN 1 AND 10000)),
 priority SMALLINT NOT NULL CHECK (priority BETWEEN 1 AND 10),
 requested_amount_minor BIGINT NOT NULL CHECK (requested_amount_minor >= 0),
 allocated_amount_minor BIGINT NOT NULL DEFAULT 0 CHECK (allocated_amount_minor >= 0),
 status TEXT NOT NULL CHECK (status IN ('pending', 'success', 'skipped', 'failed', 'retrying')),
 skip_reason TEXT NOT NULL DEFAULT '',
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX allocations_split_execution_idx ON allocations (split_execution_id);
CREATE INDEX allocations_split_rule_idx ON allocations (split_rule_id);

-- A Transfer intent is the hand-off from a Beneficiary Allocation to the
-- transfer path (issue 12 owns retries and reconciliation).
CREATE TABLE transfers (
 id TEXT PRIMARY KEY,
 allocation_id TEXT NOT NULL UNIQUE REFERENCES allocations (id) ON DELETE CASCADE,
 user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
 beneficiary_id TEXT NOT NULL REFERENCES beneficiaries (id) ON DELETE RESTRICT,
 salary_payment_id TEXT NOT NULL REFERENCES salary_payments (id) ON DELETE RESTRICT,
 amount_minor BIGINT NOT NULL CHECK (amount_minor > 0),
 currency TEXT NOT NULL DEFAULT 'NGN',
 status TEXT NOT NULL DEFAULT 'pending',
 provider_reference TEXT NOT NULL DEFAULT '',
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);