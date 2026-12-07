DROP TABLE IF EXISTS notification_preferences;

DROP INDEX IF EXISTS notifications_email_due_idx;
DROP INDEX IF EXISTS notifications_event_dedupe_idx;

ALTER TABLE notifications
 DROP COLUMN IF EXISTS sent_at,
 DROP COLUMN IF EXISTS next_attempt_at,
 DROP COLUMN IF EXISTS attempts,
 DROP COLUMN IF EXISTS status,
 DROP COLUMN IF EXISTS class,
 DROP COLUMN IF EXISTS channel,
 DROP COLUMN IF EXISTS event_key;