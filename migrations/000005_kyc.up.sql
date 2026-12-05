-- KYC verification and eligibility gating (issue 04).
--
-- kyc_verifications: one row per verification attempt; only the masked
-- identifier, SHA-256 hash, provider reference, and result are retained.
-- Raw identifiers and selfies are never stored.
-- kyc_states: one row per user with the current Verification Status, failure
-- reason, and attempt count for retryable failures.

CREATE TABLE kyc_verifications (
 id TEXT PRIMARY KEY,
 user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
 identifier_type TEXT NOT NULL CHECK (identifier_type IN ('bvn', 'nin')),
 identifier_masked TEXT NOT NULL,
 identifier_hash TEXT NOT NULL,
 provider_reference TEXT NOT NULL UNIQUE,
 status TEXT NOT NULL
   CHECK (status IN ('pending_review', 'action_required', 'approved', 'rejected')),
 reason TEXT NOT NULL DEFAULT '',
 match_score INTEGER NOT NULL DEFAULT 0,
 created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX kyc_verifications_user_id_idx ON kyc_verifications (user_id);

CREATE TABLE kyc_states (
 user_id TEXT PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
 status TEXT NOT NULL DEFAULT 'not_started'
   CHECK (status IN ('not_started', 'in_progress', 'pending_review', 'action_required',
                     'approved', 'rejected', 're_verification_required')),
 failure_reason TEXT NOT NULL DEFAULT '',
 attempts INTEGER NOT NULL DEFAULT 0,
 provider_reference TEXT,
 updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
