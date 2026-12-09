# 18: Contract, deployment, and demo readiness

**What to build:** The delivered API is usable by a separate web or mobile team from documentation alone: a committed OpenAPI contract with Swagger UI, a generated Postman collection, curl examples, stable status enums and timestamps, a live deployment, seed data, a demo script, and a README and tool-choice writeup. The opt-in sandbox smoke suite covers Dojah verification, Paystack Salary Account provisioning, bank resolution, a happy-path Transfer, and a real webhook payload shape.

**Blocked by:** 16 (Admin and Salary Pay-in), 17 (Jobs, scheduler, and lifecycle cleanup)

**Status:** done
**Closed by:** 944fb51 (merged to main before the integration branch was cut; acceptance checkboxes not individually re-verified)

- [ ] The committed OpenAPI spec matches the implemented routes, payloads, errors, and enums.
- [ ] Swagger UI is served at `/docs`; the Postman collection is generated from the spec.
- [ ] Errors, pagination, money representation, idempotency semantics, and RFC 3339 UTC timestamps are consistent across the API.
- [ ] The service deploys from environment configuration with migrations applied; production refuses development secrets.
- [ ] GitHub Actions runs unit tests and real-Postgres integration tests.
- [ ] Seed data and a 3 to 5 minute demo script cover register, verify, KYC, Salary Account, salary credit, split, Transfer, and receipt.
- [ ] The README documents setup, endpoints, tool choices, and the test-only simulate-credit fallback.
- [ ] The sandbox smoke suite passes when sandbox credentials are present and is skipped otherwise.
