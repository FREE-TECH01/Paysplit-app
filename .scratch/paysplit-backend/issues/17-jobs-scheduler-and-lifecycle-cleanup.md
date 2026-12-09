# 17: Jobs, scheduler, and lifecycle cleanup

**What to build:** Background work runs on the Postgres job table with `FOR UPDATE SKIP LOCKED`, bounded attempts, exponential backoff, and a dead-letter state; scheduler leadership uses a Postgres advisory lock. An authenticated, idempotent `POST /internal/tick` wakes the worker and is safe for an external cron. Scheduled work covers transfer retries, Transfer and DVA reconciliation, Salary Account provisioning retry, payday reminders, monthly summaries, outbox dispatch, and daily session and idempotency-key expiry.

**Blocked by:** 12 (Beneficiary Transfers, retries, and reconciliation), 15 (Notification event matrix and preferences)

**Status:** done
**Closed by:** fb3f26a (merged to main before the integration branch was cut; acceptance checkboxes not individually re-verified)

- [ ] Jobs are claimed with `FOR UPDATE SKIP LOCKED`; only one scheduler leader runs scheduled work.
- [ ] Failed jobs retry with exponential backoff, bounded attempts, and reach dead-letter.
- [ ] `POST /internal/tick` requires the internal credential and is idempotent under repeat calls.
- [ ] Transfer retry runs every minute; Transfer reconciliation every five minutes; DVA reconciliation every fifteen minutes.
- [ ] Salary Account provisioning retry runs hourly.
- [ ] The payday reminder runs daily at 08:00 Africa/Lagos; the monthly summary runs on the 1st.
- [ ] Expired sessions and idempotency keys are cleaned up daily.
- [ ] Worker restarts do not lose in-flight work.
