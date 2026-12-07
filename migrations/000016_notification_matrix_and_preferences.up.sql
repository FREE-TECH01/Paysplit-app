-- Notifications: transactional outbox, in-app records, event matrix, and
-- preferences (issue 15, spec §13).
--
-- The notifications table already existed as in-app alerts (issue 03). It now
-- also carries the email channel of the event matrix: one row per recipient
-- and channel, written in the same transaction as the business event.

ALTER TABLE notifications
 ADD COLUMN event_key TEXT NOT NULL DEFAULT '',
 ADD COLUMN channel TEXT NOT NULL DEFAULT 'in_app'
  CHECK (channel IN ('email', 'in_app')),
 ADD COLUMN class TEXT NOT NULL DEFAULT 'optional'
  CHECK (class IN ('mandatory', 'optional')),
 ADD COLUMN status TEXT NOT NULL DEFAULT 'pending'
  CHECK (status IN ('pending', 'sent', 'dead')),
 ADD COLUMN attempts INT NOT NULL DEFAULT 0,
 ADD COLUMN next_attempt_at TIMESTAMPTZ,
 ADD COLUMN sent_at TIMESTAMPTZ;

-- Deduplication (story 98): one row per event, per recipient, per channel.
-- A business event retried after a crash finds its rows already written.
-- Legacy rows without an event key are exempt.
CREATE UNIQUE INDEX notifications_event_dedupe_idx
 ON notifications (event_key, user_id, channel)
 WHERE event_key <> '';

-- The delivery worker's claim path (spec §15: send outbox notifications).
CREATE INDEX notifications_email_due_idx
 ON notifications (next_attempt_at)
 WHERE channel = 'email' AND status = 'pending';

-- Preferences (story 97): optional alerts can be muted per event; mandatory
-- notices ignore preferences entirely and are never given a row.
CREATE TABLE notification_preferences (
 user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
 event_key TEXT NOT NULL,
 muted BOOLEAN NOT NULL DEFAULT false,
 updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 PRIMARY KEY (user_id, event_key)
);