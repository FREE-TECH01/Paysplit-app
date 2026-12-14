# 03: Make background reconciliation worker mandatory in production

**What to deliver:** `INTERNAL_CREDENTIAL` is required in production; readiness fails if the worker/cron is not configured. Beneficiary transfers settle or fail instead of sticking in `pending` forever with money trapped in `TRANSFERS_PAYABLE`.

**Blocked by:** None (can start immediately).

**Status:** implemented

- [x] Production config validation requires `INTERNAL_CREDENTIAL` — `internal/config/config.go` rejects startup in `APP_ENV=production` without a strong `INTERNAL_CREDENTIAL`.
- [x] Readiness endpoint fails when no job worker or cron is configured — `internal/httpapi/router.go` `ready` returns `service_unavailable` with `background_worker: not configured` in production when `Jobs` is nil or `InternalCredential` is unset.
- [x] Transfers in `TRANSFERS_PAYABLE` are settled or failed by the background worker rather than stuck indefinitely — the in-process worker (`cmd/api/main.go` `runJobWorker`) runs `KindTransferReconcile` every 5 minutes via `internal/jobs` and `internal/transfers/reconciliation.go`, and `POST /internal/tick` wakes it on demand.
- [x] README documents the external cron requirement for `/internal/tick`.
