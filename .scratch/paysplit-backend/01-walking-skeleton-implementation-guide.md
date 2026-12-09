# How Ticket 01 Was Built, Step by Step (Beginner Guide)

This file explains how the walking skeleton went from an empty repo to the working code on `main` today — commit by commit, file by file, in plain English.

**The starting point ("zero"):** the repo had only docs — the PRD, the spec, GLOSSARY.md, and ADRs (architecture decision records). No Go code at all. Commit `584767a` added the spec text. Everything below was built on top of that.

Three code commits did the work:

1. `875ba89` — the big one: built the whole skeleton (26 files, ~2,500 lines).
2. `bc26fb1` — hardening pass: fixed error paths and vocabulary.
3. `6519417` — finished the fake providers: webhooks, lookups, call counters.

---

## Commit 1: `875ba89` — "add walking skeleton and provider test seam"

This built the entire runnable service. Think of it as: project scaffolding → settings → database → web layer → provider plugs → tests → deploy config.

### Project scaffolding (so Go and Docker understand the repo)

| File | What it is | Plain English |
|---|---|---|
| `go.mod` / `go.sum` | The ingredient list | Says "this is a Go project, here are the libraries it uses and their exact versions" (chi for routing, pgx for Postgres, golang-migrate for migrations). |
| `.gitignore` | What git ignores | Don't commit binaries, `.env` secrets files, or test output. |
| `.dockerignore` | What Docker ignores | Same idea for the container image: keep secrets and junk out. |
| `Dockerfile` | The shipping box recipe | Two stages: stage 1 builds the Go binary, stage 2 copies it into a tiny secure image that runs `/paysplit-api` on port 8080. |
| `.env.example` | A blank settings form | Lists every environment variable with safe placeholder values. You copy it to `.env` and fill in real ones locally. Real secrets are never committed. |
| `README.md` | The instruction manual | How to run the service, every setting, what `/healthz` and `/readyz` return, the error shape, how tests work, how migrations work, how the container works. |

### Settings: `internal/config/config.go` (+ `config_test.go`)

**What it does:** reads all configuration from environment variables and validates it.

- `Load(getenv)` takes a function that reads env vars (passing a function instead of reading the environment directly makes it trivially testable — tests pass a fake map).
- Every setting gets a safe development default (`:8080`, `fake` providers, etc.) except `DATABASE_URL`, which is required.
- `validate()` enforces the rules: `APP_ENV` must be development/test/production; URLs must be postgres-shaped; numbers/durations must parse; provider names must be known.
- **Production safety:** if `APP_ENV=production`, it refuses to start when `JWT_SECRET` is short or a well-known dev value, when `ENCRYPTION_KEY` isn't exactly 32 bytes of base64, when fake providers are on without `ALLOW_FAKE_PROVIDERS=true`, or when the DB URL disables TLS. Fail-fast beats running insecurely.
- `Redacted()` renders settings for logs with passwords and secrets replaced by `<redacted>`.
- `config_test.go` proves all of this: defaults work, bad values are rejected, production rejects each weak secret individually, strong production config passes, and `Redacted()` leaks nothing.

### Database: `internal/database/database.go` (+ `database_test.go`), `migrations/`

**What it does:** connects to Postgres and applies schema changes.

- `Open()` parses the connection string, opens a connection pool (a set of reusable connections, capped by `DB_MAX_CONNS`), and pings the database. If the ping fails, the service won't start — better than serving with no database.
- `Migrate()` runs the embedded SQL migration files (`migrations/*.sql`, baked into the binary via `migrations.go`'s `go:embed`) using golang-migrate. Safe to run when already up to date.
- `000001_init.up.sql` creates the first tiny table, `service_metadata` (one row: `service = paysplit-api`). It exists only to prove migrations run; real domain tables come in later tickets. The `.down.sql` drops it again.
- `database_test.go` uses the `testutil` helper (below) to migrate a fresh isolated schema and checks the seed row, the version table, and that re-migrating is a no-op.

### The web layer: `internal/httpapi/` (router, errors, middleware)

**`router.go` — the front door.** `New(deps)` takes the logger, the database pinger, timeouts, and the two provider ports, and returns the HTTP handler. It wires middleware (see below), a 404 handler, a 405 handler, and exactly two routes: `GET /healthz` (always `{"status":"ok"}`, never touches the DB) and `GET /readyz` (pings Postgres within `READINESS_TIMEOUT`; returns `{"status":"ready"}` or a 503 envelope with `details: {"postgres": "unavailable"}`).

**`errors.go` — the one error shape.** Defines stable codes (`not_found`, `service_unavailable`, `internal_error`, …), the `APIError` type (status + code + safe message + details + a hidden internal cause for logs only), and `WriteError`, which always writes the `{"error": {code, message, details, request_id}}` envelope. Unknown errors become generic `internal_error` so internals never leak; the real cause goes to logs only. `WriteJSON` writes success bodies.

**`middleware.go` — the conveyor belt every request passes through:**
- `RequestID`: accepts your `X-Request-ID` if it looks valid, otherwise generates a random one; stamps it on the response and the request context so everything downstream (handlers, logs, error bodies) uses the same ID.
- `LogRequests`: writes one JSON line per request — request ID, method, path, status, bytes, duration. Deliberately never logs headers, bodies, query strings, or response bodies (that's where secrets live).
- `Recover`: catches a panicking handler and turns it into a 500 envelope instead of crashing the server; logs the panic type, not its (possibly sensitive) value.
- `SecurityHeaders`: sets `nosniff`, `DENY` framing, and `no-referrer` on every response.

### Provider plugs: `internal/provider/provider.go`, `internal/provider/fake/fake.go`, `internal/providers/providers.go`

**`provider.go` — the ports (interfaces).** Declares what the app needs without saying how: `VerificationProvider` (verify identity, parse verification webhooks) and `PaymentProvider` (provision Salary Account, list banks, resolve accounts, initiate/lookup Transfers, parse payment webhooks), plus all the normalized types (`VerificationStatus`, `TransferStatus`, `SalaryAccount`, …) using GLOSSARY.md vocabulary. Two sentinel errors: `ErrProviderUnavailable` (timeout/5xx — retryable) and `ErrInvalidWebhookSignature`.

**`fake/fake.go` — the fake adapters.** In-memory implementations used for tests and local dev. The verification fake approves by default; the payment fake returns an active account, a two-bank list, and successful Transfers. Both let tests script behavior: queue specific results, inject errors, and count calls — so later tickets can test failure, retry, and webhook paths deterministically without touching real Dojah/Paystack sandboxes.

**`providers/providers.go` — the selector.** `New(Options{Verification, Payment})` picks the adapter pair at process startup from the env-provided names. Today only `"fake"` works; `"dojah"`/`"paystack"` are reserved names for later slices, anything else is an "unknown adapter" error. Application code only ever sees the interfaces.

### Wiring it together: `cmd/api/main.go`

The startup sequence, in order: read config → build logger → select providers → run migrations → open DB pool → build router → serve HTTP with sensible timeouts → on Ctrl-C/SIGTERM, shut down gracefully within `SHUTDOWN_TIMEOUT`. Any step failing logs the error and exits non-zero (this is the "fail fast" behavior the prod-safety test relies on).

### Logging: `internal/logging/logging.go`

Tiny helper: builds a JSON `slog` logger at the configured level (`debug`/`info`/`warn`/`error`). One line per event on stdout.

### Test helpers: `internal/testutil/postgres.go`

**The heart of the "test seam".** `Postgres(t)` takes the real database named by `TEST_DATABASE_URL`, creates a throwaway schema (`test_<random>`), applies all migrations into it, and returns a pool scoped to that schema. Each test gets total isolation; the schema is dropped on cleanup. `PoolWithoutServer(t)` returns a pool pointed at a closed port, for proving `/readyz` fails without waiting on real timeouts. Tests skip (not fail) when no database URL is set, so plain `go test` works anywhere; CI always provides one.

### Tests proving the skeleton: `internal/httpapi/router_test.go`, `internal/providers/providers_test.go`

- `router_test.go` boots the **real router** with a **real Postgres** schema and sends **real HTTP requests**: health shape, readiness-ready, readiness-down (503 envelope with `postgres: unavailable`), every-error-uses-the-envelope (404 + 405), request-ID echo/replace semantics, structured logs containing the request ID and zero secrets (it fires a request stuffed with a BVN, account number, and bearer token, then greps the logs), missing-dependency rejection, and panic→500-envelope behavior.
- `providers_test.go` proves the fake selector returns working adapters (verify approves, provisioning returns an active account) and rejects unknown/unimplemented names.

### Deploy automation: `.github/workflows/ci.yml`

GitHub Actions: on push/PR, start a real Postgres 18 container, set `TEST_DATABASE_URL`, then `go mod verify`, `go vet`, and `go test -race -count=1 ./...`. This is the checkbox "passes in CI" made concrete.

---

## Commit 2: `bc26fb1` — "harden skeleton error paths and align provider vocabulary"

A review/cleanup pass over commit 1. Five files:

- `internal/config/config.go` — hardened error paths (e.g. database-URL parse errors no longer echo the raw URL, which can contain a password, into the error message).
- `internal/httpapi/router_test.go` — added coverage for the hardened paths (+33 lines of tests).
- `internal/provider/provider.go` — aligned comments and status vocabulary with GLOSSARY.md (clarified that a provider *result* is one of approved/action_required/rejected/pending_review, while the other states describe the User's stored lifecycle; a timeout is `ErrProviderUnavailable`, not a status).
- `internal/providers/providers.go` — aligned adapter-selection errors with the same vocabulary.
- `internal/httpapi/router.go` — one-line fix in the same pass.

Net effect: same behavior, fewer ways to leak secrets through errors, and comments that say exactly what the glossary means.

---

## Commit 3: `6519417` — "complete fake provider scripting seam"

Finished the fakes so later tickets never need another seam. Two files:

- `internal/provider/provider.go` (+14 lines) — added the two sentinel errors the fakes and future slices share: `ErrProviderUnavailable` and `ErrInvalidWebhookSignature`.
- `internal/provider/fake/fake.go` (+57 net lines):
  - `WebhookSignatureHeader` constant + `SetWebhookSecret()` on both fakes: when a secret is set, `ParseWebhook` rejects callbacks without the matching header — this is how later webhook tickets test "valid signature accepted, forged signature rejected, duplicate delivery ignored" deterministically.
  - Payment fake gained `QueueLookupResult` / `SetLookupError` / `LookupTransferCalls()`: previously `LookupTransfer` always returned success and wasn't counted; now tests can script "provider says still processing / failed" and assert how many reconciliation lookups happened (needed for the retry/reconciliation tickets).
  - `LookupTransfer` now shares the same queue-then-default shape as `InitiateTransfer`, and payment `ParseWebhook` enforces the signature check.

---

## Where things stand now

Every ticket checkbox is implemented and verified live (health, readiness up/down, envelope, migrations, prod refusal, provider selection, secret-free logs, full `go test -race` green against real Postgres). The known review findings (request-ID regex stricter than README text, provider fields on `httpapi.Dependencies` not yet consumed, `/api/v1` prefix and `/internal/tick` belonging to later tickets) are intentional skeleton-vs-future-scope boundaries, not blockers: the router accepts the provider ports today so later slices use them without changing startup.
