DROP TABLE IF EXISTS reconciliation_issues;
DROP TABLE IF EXISTS payment_webhook_events;

DROP INDEX IF EXISTS transfers_open_idx;
DROP INDEX IF EXISTS transfers_due_idx;

ALTER TABLE transfers
 DROP COLUMN IF EXISTS uncertain,
 DROP COLUMN IF EXISTS campaign,
 DROP COLUMN IF EXISTS failure_message,
 DROP COLUMN IF EXISTS failure_reason,
 DROP COLUMN IF EXISTS settled_at,
 DROP COLUMN IF EXISTS initiated_at,
 DROP COLUMN IF EXISTS next_attempt_at,
 DROP COLUMN IF EXISTS attempts;