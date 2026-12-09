# Ticket 01 Explained in Plain English

Think of this ticket like building the **empty shell of a house** before adding rooms. No salary-splitting features yet. Just: does the server start, talk to the database, answer "I'm alive", and fail safely?

## Line 1: The title

> `# 01: Walking skeleton and test seam`

- **Walking skeleton** = the smallest possible version of the app that actually runs from top to bottom (start → connect to database → answer web requests).
- **Test seam** = the one place where tests are allowed to swap real things for fake things. Here, that place is the two provider plugs (explained below). Everything else in tests is real.

## Line 2: "What to build"

> `A deployable Go HTTP service that proves the stack works end to end...`

Broken into pieces:

- **"Deployable Go HTTP service"** — A program written in Go that listens on the internet for requests (like `GET /healthz`) and can be put on a real server (Render) inside a container (Docker).
- **"Config parsing with production safety checks"** — The app reads settings from environment variables (passwords, database address, keys). In `production` mode it refuses to start if you left in lazy development secrets like `secret` or `change-me`. This stops you from accidentally shipping an insecure app.
- **"Postgres connection and migrations"** — The app connects to a Postgres database. **Migrations** are numbered SQL files (e.g. `000001_init.up.sql`) that create tables. "Apply cleanly to a fresh database" means: on an empty database, running them creates everything with no errors.
- **"The standard JSON error envelope"** — Every error looks the same, so the phone app / website team only writes error-handling code once:
  ```json
  {"error": {"code": "not_found", "message": "...", "details": {}, "request_id": "..."}}
  ```
  `code` is a stable word computers can switch on (`not_found`). It never changes spelling. `request_id` is a unique ID stamped on that one request.
- **"Health and readiness endpoints"** — Two simple URLs for computers (not humans):
  - `GET /healthz` → "Is this program alive?" Always answers `{"status":"ok"}`. Does not touch the database.
  - `GET /readyz` → "Are you ready for real traffic?" It pings Postgres. If the database is down, it returns `503` with `service_unavailable`.
- **"Request IDs and structured logs"** — Every request gets an `X-Request-ID` (either yours, if it looks valid, or a random one the server makes). Every log line is one JSON object containing that ID, so you can trace everything that happened for one request. Logs record only metadata (method, path, status, time) — never passwords, tokens, ID numbers, or account numbers.
- **"A test harness that sends real HTTP requests to the running router against a real Postgres database"** — Tests don't fake the web layer or the database. They boot the real router, send real HTTP calls (`httptest` server), and talk to a real Postgres. Each test gets its own isolated database schema (like `test_a1b2c3`) so tests can't pollute each other.
- **"The `VerificationProvider` and `PaymentProvider` ports exist with deterministic fake adapters selected at startup"** — A **port** is a Go interface: a promise like "I can verify an identity" without saying *how*. An **adapter** is one way of keeping that promise (real Dojah, real Paystack, or a **fake** that just pretends). "Selected at startup" means an environment variable (`VERIFICATION_PROVIDER=fake`) picks which one, and the rest of the code never changes. "Deterministic" means the fake always behaves the same way (approve by default, or play a scripted result you queued), so tests never flake.

## Line 3: "Blocked by: None"

> `**Blocked by:** None (can start immediately)`

Nothing needs to finish first. This is the first ticket on purpose.

## Line 4: "Status: ready-for-agent"

> `**Status:** ready-for-agent`

Project-management speak for "the description is clear enough that someone (or an AI) can just go build it."

## The 7 checkboxes

- [ ] **"The service starts from environment configuration; production refuses to start with development secrets."**
  Plain meaning: `DATABASE_URL`, `JWT_SECRET`, etc. come from the environment, not hard-coded. If `APP_ENV=production` and secrets are short, well-known, or fake-mode is on without explicit permission, the app crashes immediately with a `config: ...` error instead of running insecurely. Verified by: starting the app with bad and good production values.

- [ ] **"Migrations apply cleanly to a fresh Postgres database."**
  Plain meaning: point the app (or tests) at an empty database and the SQL files build every table without errors, and running them twice doesn't break anything. Verified by: the `database_test.go` test that migrates a fresh schema and checks the version table.

- [ ] **"`GET /healthz` and `GET /readyz` return the documented shapes; readiness fails when Postgres is unavailable."**
  Plain meaning: `/healthz` returns exactly `{"status":"ok"}`; `/readyz` returns `{"status":"ready"}` when the DB pings, and a `503` error envelope with `details: {"postgres": "unavailable"}` when it doesn't. Verified by: curl both URLs, then kill Postgres and curl `/readyz` again.

- [ ] **"Every error response uses the documented error envelope with a stable code and a request ID."**
  Plain meaning: 404 (page not found), 405 (wrong method), 500 (crash), 503 (not ready) — all return the same `{"error": {...}}` shape, and the `request_id` in the body matches the `X-Request-ID` response header. Verified by: requesting a bad URL and comparing header vs body.

- [ ] **"An HTTP integration test against real Postgres passes in CI."**
  Plain meaning: GitHub Actions starts a real Postgres 18 container, sets `TEST_DATABASE_URL`, and runs `go test -race ./...`. Tests skip gracefully if no database exists locally, but CI always has one, so the suite always really runs there. Verified by: green CI run.

- [ ] **"Fake `VerificationProvider` and `PaymentProvider` adapters can be selected at startup without changing application code."**
  Plain meaning: `VERIFICATION_PROVIDER=fake` / `PAYMENT_PROVIDER=fake` picks the fakes; `bogus` gives an "unknown adapter" error; real names (`dojah`/`paystack`) honestly say "not implemented yet". The web layer receives only the interfaces, so later slices can use them without rewiring startup. The fakes can queue results (`QueueResult`), inject errors (`SetError`), count calls, and check webhook signatures (`SetWebhookSecret`).

- [ ] **"Structured JSON logs include request IDs and never log raw identity data, account numbers, secrets, or tokens."**
  Plain meaning: each log line is valid JSON with a `request_id` field. The code deliberately never logs headers, bodies, query strings, or error guts — only method, path, status, byte count, duration. Sending a BVN, account number, or bearer token in a request leaves zero trace in the logs. Verified by: the log test that fires a request full of secrets and greps the logs for them.
