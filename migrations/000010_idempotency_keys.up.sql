-- Idempotent money endpoints (issue 07).
--
-- A manual money endpoint may be retried by a client that lost the response.
-- The unique pair of User and route and key is what lets a retry replay the
-- stored response instead of executing the action twice. Keys and their stored
-- responses live for 24 hours and are removed by the daily cleanup job.

CREATE TABLE idempotency_keys (
 id TEXT PRIMARY KEY,
 user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
 route TEXT NOT NULL,
 idempotency_key TEXT NOT NULL,
 -- The request hash decides replay from conflict: the same key with a
 -- different body must never replay a stored response.
 request_hash TEXT NOT NULL,
 -- NULL while the action is in flight; the response is stored on completion.
 -- The body is kept verbatim (TEXT, not JSONB) so a replay is byte-identical
 -- to the response the client originally received.
 response_status INT,
 response_body TEXT,
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 expires_at TIMESTAMPTZ NOT NULL,
 UNIQUE (user_id, route, idempotency_key)
);

-- The daily cleanup job deletes expired keys by expiry.
CREATE INDEX idempotency_keys_expires_at_idx ON idempotency_keys (expires_at);