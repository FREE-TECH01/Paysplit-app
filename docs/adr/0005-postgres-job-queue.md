# Background work runs on PostgreSQL, not a separate queue

The API and a worker run in one Render service. Jobs are rows in a `jobs` table claimed with `FOR UPDATE SKIP LOCKED`; scheduler leadership uses a PostgreSQL advisory lock, and a free external cron ping wakes the worker. We chose this over Redis/BullMQ to avoid a second stateful dependency and a paid worker while keeping at-least-once delivery and restart safety. The trade-off is lower throughput, which is acceptable for the expected volume.
