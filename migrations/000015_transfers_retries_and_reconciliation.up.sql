-- Beneficiary Transfers, retries, and Reconciliation (issue 12).
--
-- A Transfer is handed to the payment provider exactly once, under a provider
-- reference generated when the Transfer is created and reused on every retry.
-- The retry and Reconciliation columns below are what let a crash, a missed
-- webhook, or an uncertain provider call be recovered without paying twice.

ALTER TABLE transfers
 ADD COLUMN attempts INT NOT NULL DEFAULT 0 CHECK (attempts >= 0),
 -- When the next attempt may run. A Transfer that is due is one the retry
 -- sweep claims; NULL means no attempt is scheduled, which is where a settled
 -- or terminal Transfer lands.
 ADD COLUMN next_attempt_at TIMESTAMPTZ DEFAULT now(),
 -- Which campaign of attempts this is. A manual retry starts a new campaign,
 -- and each campaign posts its own Ledger entries, so the business reference
 -- stays unique across retries.
 ADD COLUMN campaign INT NOT NULL DEFAULT 0 CHECK (campaign >= 0),
 -- When the provider was last asked to move the money, and when the Transfer
 -- reached a terminal state.
 ADD COLUMN initiated_at TIMESTAMPTZ,
 ADD COLUMN settled_at TIMESTAMPTZ,
 -- Normalized failure code and the actionable message shown to the User.
 ADD COLUMN failure_reason TEXT NOT NULL DEFAULT '',
 ADD COLUMN failure_message TEXT NOT NULL DEFAULT '',
 -- An attempt whose outcome the provider never confirmed (timeout or 5xx). An
 -- uncertain Transfer is Reconciled before it is retried, so a payment that
 -- may already have landed is never sent again.
 ADD COLUMN uncertain BOOLEAN NOT NULL DEFAULT false;

-- The retry sweep claims due Transfers; the Reconciliation job polls the ones
-- still in flight. Both are partial so settled Transfers stay out of the way.
CREATE INDEX transfers_due_idx ON transfers (next_attempt_at)
 WHERE status IN ('pending', 'retrying');
CREATE INDEX transfers_open_idx ON transfers (status)
 WHERE status IN ('pending', 'processing', 'retrying');

-- Every payment webhook is deduplicated by provider and event ID and kept as
-- the raw event, so a replay is acknowledged without side effects (spec §12).
CREATE TABLE payment_webhook_events (
 provider TEXT NOT NULL,
 event_id TEXT NOT NULL,
 event_type TEXT NOT NULL DEFAULT '',
 provider_reference TEXT NOT NULL DEFAULT '',
 raw_payload JSONB NOT NULL,
 transfer_id TEXT REFERENCES transfers (id) ON DELETE SET NULL,
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 PRIMARY KEY (provider, event_id)
);

CREATE INDEX payment_webhook_events_transfer_idx ON payment_webhook_events (transfer_id);

-- A Reconciliation mismatch an operator must investigate (spec §10). At most
-- one open issue per Transfer per kind, so repeated Reconciliation runs against
-- the same mismatch record one issue instead of one per poll.
CREATE TABLE reconciliation_issues (
 id TEXT PRIMARY KEY,
 kind TEXT NOT NULL CHECK (kind IN (
  'transfer_status_mismatch',
  'transfer_amount_mismatch',
  'transfer_unsettled',
  'ledger_mismatch')),
 transfer_id TEXT REFERENCES transfers (id) ON DELETE RESTRICT,
 user_id TEXT REFERENCES users (id) ON DELETE CASCADE,
 expected TEXT NOT NULL DEFAULT '',
 observed TEXT NOT NULL DEFAULT '',
 detail TEXT NOT NULL DEFAULT '',
 status TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'resolved')),
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 resolved_at TIMESTAMPTZ
);

CREATE INDEX reconciliation_issues_status_idx ON reconciliation_issues (status);
CREATE INDEX reconciliation_issues_transfer_idx ON reconciliation_issues (transfer_id);

CREATE UNIQUE INDEX reconciliation_issues_one_open_idx
 ON reconciliation_issues (kind, transfer_id)
 WHERE status = 'open' AND transfer_id IS NOT NULL;