-- Background jobs and scheduler (issue 17, spec §15, ADR 0005).
--
-- Every unit of background work is a row here. A worker claims due rows with
-- FOR UPDATE SKIP LOCKED, so two workers never run the same job; a claimed row
-- stays 'running' until it completes, and a worker that dies mid-run leaves a
-- stale lease that the next worker reclaims. Failure moves the row back to
-- 'pending' with exponential backoff until attempts are spent, then 'dead'.
--
-- Recurring work is scheduled by inserting a row keyed by the schedule's time
-- window. The partial unique index makes enqueueing the same window twice a
-- no-op, which is what makes POST /internal/tick idempotent.

CREATE TABLE jobs (
 id TEXT PRIMARY KEY,
 -- The unit of work, for example transfer_retry or payday_reminder.
 kind TEXT NOT NULL,
 -- The window a recurring job belongs to; empty for one-off work. Unique per
 -- kind so a repeated tick in the same window enqueues nothing.
 dedupe_key TEXT NOT NULL DEFAULT '',
 payload JSONB NOT NULL DEFAULT '{}'::jsonb,
 status TEXT NOT NULL DEFAULT 'pending'
  CHECK (status IN ('pending', 'running', 'done', 'dead')),
 -- When the job may next run; a claimed row keeps its old value until it is
 -- rescheduled on failure.
 run_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 attempts INT NOT NULL DEFAULT 0 CHECK (attempts >= 0),
 max_attempts INT NOT NULL DEFAULT 5 CHECK (max_attempts > 0),
 last_error TEXT NOT NULL DEFAULT '',
 -- Set while status = 'running'. A lease older than the worker's staleness
 -- window is reclaimed, so a restart never loses in-flight work.
 locked_at TIMESTAMPTZ,
 locked_by TEXT NOT NULL DEFAULT '',
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 completed_at TIMESTAMPTZ
);

CREATE UNIQUE INDEX jobs_dedupe_idx ON jobs (kind, dedupe_key)
 WHERE dedupe_key <> '';

-- The worker's claim path: pending rows that are due, plus running rows whose
-- lease has gone stale.
CREATE INDEX jobs_due_idx ON jobs (run_at)
 WHERE status IN ('pending', 'running');

CREATE INDEX jobs_kind_status_idx ON jobs (kind, status);
