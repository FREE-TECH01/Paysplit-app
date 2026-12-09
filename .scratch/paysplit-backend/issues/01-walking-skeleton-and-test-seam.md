# 01: Walking skeleton and test seam

**What to build:** A deployable Go HTTP service that proves the stack works end to end: config parsing with production safety checks, Postgres connection and migrations, the standard JSON error envelope, health and readiness endpoints, request IDs and structured logs, and a test harness that sends real HTTP requests to the running router against a real Postgres database. The `VerificationProvider` and `PaymentProvider` ports exist with deterministic fake adapters selected at startup, so later slices can test failure, retry, and webhook paths without adding an internal seam.

**Blocked by:** None (can start immediately)

**Status:** done
**Closed by:** 875ba89 (merged to main before the integration branch was cut; acceptance checkboxes not individually re-verified)

- [ ] The service starts from environment configuration; production refuses to start with development secrets.
- [ ] Migrations apply cleanly to a fresh Postgres database.
- [ ] `GET /healthz` and `GET /readyz` return the documented shapes; readiness fails when Postgres is unavailable.
- [ ] Every error response uses the documented error envelope with a stable code and a request ID.
- [ ] An HTTP integration test against real Postgres passes in CI.
- [ ] Fake `VerificationProvider` and `PaymentProvider` adapters can be selected at startup without changing application code.
- [ ] Structured JSON logs include request IDs and never log raw identity data, account numbers, secrets, or tokens.
