-- Split Rules (issue 10).
--
-- A Split Rule targets exactly one Destination (a Wallet or a Beneficiary)
-- with exactly one method: fixed (kobo) or percentage (basis points). The
-- partial unique index is the database backstop behind "at most one
-- non-deleted Split Rule per Destination" (spec §7); freed Destinations can
-- be re-targeted after a soft-delete.

CREATE TABLE split_rules (
 id TEXT PRIMARY KEY,
 user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
 name TEXT NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
 destination_type TEXT NOT NULL CHECK (destination_type IN ('wallet', 'beneficiary')),
 destination_id TEXT NOT NULL,
 method TEXT NOT NULL CHECK (method IN ('fixed', 'percentage')),
 amount_minor BIGINT CHECK (amount_minor IS NULL OR amount_minor > 0),
 basis_points INT CHECK (basis_points IS NULL OR (basis_points BETWEEN 1 AND 10000)),
 priority SMALLINT NOT NULL CHECK (priority BETWEEN 1 AND 10),
 status TEXT NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'active', 'paused', 'deleted')),
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 CONSTRAINT split_rules_method_value CHECK (
  (method = 'fixed' AND amount_minor IS NOT NULL AND basis_points IS NULL) OR
  (method = 'percentage' AND amount_minor IS NULL AND basis_points IS NOT NULL)
 )
);

CREATE UNIQUE INDEX split_rules_active_destination_idx
 ON split_rules (user_id, destination_type, destination_id)
 WHERE status <> 'deleted';

CREATE INDEX split_rules_user_id_idx ON split_rules (user_id);