# PaySplit Backend

PaySplit routes confirmed salary payments from a User's dedicated Salary
Account into Wallets and Beneficiaries according to the User's Split Rules.

The delivered system is a single Go service: a versioned HTTP API under
`/api/v1`, a PostgreSQL schema managed by embedded migrations, a background
worker woken by an external cron, real Dojah and Paystack adapters alongside
deterministic fakes for tests, and a KYC, Salary Account, Wallet, Beneficiary,
Split Rule, Split Execution, Transfer, Ledger, history, and notification
surface. Production safety checks (secret strength, TLS, fake-provider refusal)
gate startup.

The implementation is governed by `GLOSSARY.md` and the ADRs in `docs/adr/`.

## API surface

Every client endpoint lives under the `/api/v1` base path. Liveness, readiness,
and the documentation surface sit at the server root instead, because they are
deployment concerns rather than part of the versioned contract.

| Area | Endpoints |
|---|---|
| Operations (root) | `GET /healthz`, `GET /readyz`, `GET /docs`, `GET /openapi.yaml` |
| Auth | `POST /api/v1/auth/register`, `/verify-email`, `/resend-verification`, `/login`, `/refresh`, `/forgot-password`, `/reset-password`, `/logout`, `/password` |
| Current user | `GET /api/v1/me`, `PATCH /api/v1/me`, `POST /api/v1/me/export` |
| KYC | `POST /api/v1/kyc/start`, `/verify`, `/retry`, `GET /api/v1/kyc/status` |
| Salary Account | `GET /api/v1/salary-account`, `POST /api/v1/salary-account/provision`, `PATCH /api/v1/salary-account/expected-date`, `GET /api/v1/salary-account/balance` |
| Beneficiaries | `GET`/`POST /api/v1/beneficiaries`, `POST /api/v1/beneficiaries/lookup`, `GET`/`PATCH`/`DELETE /api/v1/beneficiaries/{id}` |
| Wallets | `GET`/`POST /api/v1/wallets`, `GET`/`PATCH`/`DELETE /api/v1/wallets/{id}`, `GET /api/v1/wallets/{id}/transactions`, `POST /api/v1/wallets/{id}/return` |
| Split Rules | `GET`/`POST /api/v1/split-rules`, `GET`/`PATCH`/`DELETE /api/v1/split-rules/{id}`, `POST /api/v1/split-rules/{id}/activate`, `/pause`, `/resume` |
| Split Execution | `POST /api/v1/splits/run-now` (Run Now) |
| Transfers | `GET /api/v1/transfers/{id}`, `POST /api/v1/transfers/{id}/retry` |
| History | `GET /api/v1/transactions`, `GET /api/v1/transactions/{id}`, `GET /api/v1/transactions/{id}/receipt`, `GET /api/v1/statements` |
| Notifications | `GET /api/v1/notifications`, `POST /api/v1/notifications/{id}/read`, `GET`/`PATCH /api/v1/notification-preferences` |
| Admin | `POST /api/v1/admin/auth/login`, `GET`/`PATCH /api/v1/admin/me`, `POST /api/v1/admin/me/password`, `GET /api/v1/admin/users`, `GET /api/v1/admin/users/{id}`, `GET /api/v1/admin/salary-transactions`, `GET`/`POST /api/v1/admin/pay-ins`, `GET /api/v1/admin/pay-ins/{id}`, `POST /api/v1/admin/pay-ins/{id}/simulate-credit` |
| Webhooks | `POST /api/v1/webhooks/paystack`, `POST /api/v1/webhooks/dojah` |
| Internal | `POST /api/v1/internal/tick` — mounted only when `INTERNAL_CREDENTIAL` is set and a job runner exists |

That is 57 paths and 70 operations. `internal/httpapi/contract_test.go` fails if
a route registered on the router is missing from `openapi.yaml`, or if the spec
declares a path the router does not serve, so this table and the spec cannot
drift apart silently.

Conditional mounts worth knowing about: the two webhook routes only exist when
their provider's callback secret is configured, and `POST /api/v1/internal/tick`
only exists when `INTERNAL_CREDENTIAL` is set. Calling an unmounted route returns
the standard `not_found` envelope, not an HTML 404.

## Requirements

- Go 1.27+
- PostgreSQL 16+ (18 is used in CI)
- PostgreSQL test database for integration tests (`TEST_DATABASE_URL`)

## Run locally

```sh
export DATABASE_URL='postgres://postgres:postgres@localhost:5432/paysplit?sslmode=disable'
go run ./cmd/api
```

The service applies embedded migrations on startup (disable with
`DB_MIGRATE_ON_START=false`), then listens on `:8080`.

```sh
curl -i http://localhost:8080/healthz
curl -i http://localhost:8080/readyz
```

Configuration comes only from environment variables. See `.env.example`.

| Variable | Default | Notes |
|---|---|---|
| `APP_ENV` | `development` | `development`, `test`, or `production`. |
| `HTTP_ADDR` | `:8080` | Listen address. |
| `DATABASE_URL` | _(required)_ | `postgres://` or `postgresql://` URL including a database name. |
| `DB_MAX_CONNS` | `10` | Maximum pgx pool connections. |
| `DB_MIGRATE_ON_START` | `true` | Apply embedded migrations before serving. |
| `JWT_SECRET` | development value | At least 32 characters in production; development values are rejected. |
| `ENCRYPTION_KEY` | development value | Base64 of exactly 32 bytes for AES-256-GCM. |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, or `error`. |
| `VERIFICATION_PROVIDER` | `fake` | `fake` or `dojah`. Dojah needs `DOJAH_APP_ID` and `DOJAH_APP_KEY`. |
| `PAYMENT_PROVIDER` | `fake` | `fake` or `paystack`. Paystack needs `PAYSTACK_SECRET_KEY` and `PAYMENT_WEBHOOK_SECRET`. |
| `EMAIL_PROVIDER` | `fake` | `fake` or `resend`. Resend needs `RESEND_API_KEY` and `EMAIL_FROM`. |
| `DOJAH_APP_ID` | _(unset)_ | Dojah application id; required when `VERIFICATION_PROVIDER=dojah`. |
| `DOJAH_APP_KEY` | _(unset)_ | Dojah application key; required when `VERIFICATION_PROVIDER=dojah`. |
| `DOJAH_BASE_URL` | `https://sandbox.dohah.com`, **unverified** | Overrides the Dojah endpoint. The built-in default has never been checked against a live Dojah API — see [Sandbox smoke suite](#sandbox-smoke-suite). |
| `PAYSTACK_SECRET_KEY` | _(unset)_ | Paystack secret key; required when `PAYMENT_PROVIDER=paystack`. |
| `PAYSTACK_BASE_URL` | Paystack API | Overrides the Paystack endpoint. |
| `RESEND_API_KEY` | _(unset)_ | Resend API key; required when `EMAIL_PROVIDER=resend`. |
| `EMAIL_FROM` | _(unset)_ | Verified sender address; required when `EMAIL_PROVIDER=resend`. |
| `ALLOW_FAKE_PROVIDERS` | `false` | Production refuses fake adapters unless this is explicitly `true`. |
| `ADMIN_EMAIL` | _(unset)_ | Seeds the single admin account at startup; set with `ADMIN_PASSWORD`. |
| `ADMIN_PASSWORD` | _(unset)_ | Admin password; follows the normal password policy. |
| `INTERNAL_CREDENTIAL` | _(unset)_ | Authenticates `POST /internal/tick`. Required in production; the route is not mounted when unset. |
| `SHUTDOWN_TIMEOUT` | `10s` | Graceful shutdown budget. |
| `READINESS_TIMEOUT` | `2s` | PostgreSQL ping budget for readiness. |

### Production safety

The service refuses to start in `APP_ENV=production` when:

- `JWT_SECRET` is missing, shorter than 32 characters, or a known development
  value.
- `ENCRYPTION_KEY` is missing, not base64, not exactly 32 bytes, or the
  development key.
- a fake provider is selected without `ALLOW_FAKE_PROVIDERS=true`.
- `DATABASE_URL` explicitly sets `sslmode=disable`.

Secrets are never included in configuration logs. `Config.Redacted()` masks the
database password and secret-like query parameters.

## Operations endpoints

Both endpoints return JSON and always carry an `X-Request-ID` response header.

`GET /healthz` — liveness. Does not touch PostgreSQL.

```json
{"status":"ok"}
```

`GET /readyz` — readiness. Pings PostgreSQL within `READINESS_TIMEOUT`.

```json
{"status":"ready"}
```

When PostgreSQL is unavailable, readiness returns `503 Service Unavailable` with
the standard error envelope:

```json
{
  "error": {
    "code": "service_unavailable",
    "message": "The service is not ready to accept traffic.",
    "details": {"postgres": "unavailable"},
    "request_id": "..."
  }
}
```

## OpenAPI contract and Swagger UI

The committed OpenAPI specification describes the full API surface. Swagger UI
is served at `/docs`, allowing interactive exploration of the API without
leaving the browser.

- **OpenAPI spec**: `GET /openapi.yaml` — returns the YAML 3.0 specification.
- **Swagger UI**: `GET /docs` — interactive API documentation powered by
  Swagger UI 5.20.0, loading the spec from `/openapi.yaml`.
- **Postman collection**: `postman/paysplit.postman_collection.json`, committed
  and generated from `openapi.yaml`. See below.

### Postman collection

`postman/paysplit.postman_collection.json` covers all 70 documented operations,
one request each, grouped by path. Every request that takes a body carries the
example from the spec, so importing the collection and pressing Send against a
running server works without hand-editing payloads. The collection declares
`baseUrl` (`http://localhost:8080`) and `baseUrl1`
(`https://paysplit-api.onrender.com`) variables, matching the spec's two servers.

It is generated by [`openapi-to-postmanv2`](https://www.npmjs.com/package/openapi-to-postmanv2)
and regenerated with:

```sh
npx --yes openapi-to-postmanv2@6.4.6 \
  -s openapi.yaml \
  -o postman/paysplit.postman_collection.json \
  -c postman/generator-options.json \
  -p
```

`postman/generator-options.json` holds the converter options and currently
contains only `{"parametersResolution": "Example"}`. That option is load-bearing:
without it the converter fakes request bodies from the schema and emits
`<string>` / `<integer>` placeholders instead of the spec's `example:` values.

Two honest caveats about regeneration. It is reproducible in content but not
byte-identical: the converter mints fresh UUIDs for the collection, folders, and
each request on every run, and response example bodies plus faked query
parameter defaults (for example the `limit` on list endpoints) come from the
converter's schema fuzzer rather than from the spec, so those values change
between runs. Request bodies are driven by the spec's `example:` blocks and are
stable. Commit the regenerated file and let the UUID churn ride.

## Demo script

`demo.sh` is a 3-5 minute walkthrough of the end-to-end flows against a
locally started server:

- User registration, email verification, and login
- KYC verification, which provisions the Salary Account
- Salary Account details
- Beneficiary creation
- Admin: Salary Pay-in creation and test-mode credit simulation
- Split Rule creation and activation, then Run Now split execution
- The beneficiary Transfer that the execution creates
- Transaction history and receipt retrieval

Start the server with the fake providers, a payment webhook secret, and an
admin account, then run the script against it:

```sh
APP_ENV=development \
PAYMENT_PROVIDER=fake VERIFICATION_PROVIDER=fake EMAIL_PROVIDER=fake \
PAYMENT_WEBHOOK_SECRET=demo-payment-webhook-secret \
ADMIN_EMAIL=admin@paysplit.test ADMIN_PASSWORD=AdminPass12345 \
DATABASE_URL='postgres://postgres:postgres@localhost:5432/paysplit?sslmode=disable' \
go run ./cmd/api &

ADMIN_EMAIL=admin@paysplit.test ADMIN_PASSWORD=AdminPass12345 ./demo.sh
```

Both `ADMIN_EMAIL` and `ADMIN_PASSWORD` are required by the script: the Salary
Pay-in is an admin action and there is no admin self-signup.

`PAYMENT_WEBHOOK_SECRET` is required because the test-only credit simulation
signs its `charge.success` event and pushes it through the real webhook
handler; without it
`POST /api/v1/admin/pay-ins/{id}/simulate-credit` answers `409`. That
endpoint is also unavailable under `PAYMENT_PROVIDER=paystack`, because the
Paystack adapter cannot sign an outbound event — there is no live path for the
credit step, so the demo runs on fake providers. Real sandbox credentials are
for the [sandbox smoke suite](#sandbox-smoke-suite), not for this script.

The script needs `psql` and `python3`. It reads the email verification token
from the transactional `outbox`: with `EMAIL_PROVIDER=fake` the message is only
ever written to the database, and no endpoint returns the token.

Overrides: `BASE_URL` (default `http://localhost:8080`), `API_URL`,
`DATABASE_URL`, `PAY_IN_MINOR`, `RULE_FIXED_MINOR`, `TRANSFER_TIMEOUT`, and
`CHECK_SEED`. The script registers a fresh user on every run, so it is safe to
re-run.

## Seed data

`seed.sql` creates three demo accounts that can log in immediately. Apply it
after the migrations have run — the server applies them on startup:

```sh
export DATABASE_URL='postgres://postgres:postgres@localhost:5432/paysplit?sslmode=disable'
psql "$DATABASE_URL" -f seed.sql
```

| Email | Password |
|---|---|
| `ada@paysplit.test` | `DemoPass12345` |
| `bob@paysplit.test` | `DemoPass12345` |
| `carol@paysplit.test` | `DemoPass12345` |

These are local development credentials for a database running fake providers.
They are not secrets and must not be used against a real environment.

The script is idempotent and converges on the email address, so re-running it
adopts an existing account rather than failing. Its password hashes are real
Argon2id digests produced by `auth.HashPassword`, verified with
`auth.VerifyPassword`.

It seeds accounts only. Beneficiaries, Salary Accounts, and Salary Payments are
created through the API, because none of them can be written correctly from
portable SQL: a beneficiary account number is AES-256-GCM ciphertext sealed
under `ENCRYPTION_KEY`, a Salary Account is issued by the provider during KYC
approval, and a Salary Payment must be written together with its balanced
Ledger postings.

## Error envelope

Every error response uses this shape:

```json
{
  "error": {
    "code": "not_found",
    "message": "The requested resource was not found.",
    "details": {},
    "request_id": "39b1f0b3a1c94f6b9d0d4a5e8e7c2f10"
  }
}
```

`details` is always an object. The `request_id` matches `X-Request-ID`.

### Error codes

Clients switch on `error.code`, so these strings are part of the contract and
must not change. All of them are declared in
`internal/httpapi/errors.go`; if you add a constructor there, add a row here.

| Code | HTTP status | Raised when |
|---|---|---|
| `validation_error` | 422 | A request field fails validation. |
| `bad_request` | 400 | The request is malformed before it can be parsed. |
| `unauthorized` | 401 | Missing, expired, or invalid credentials. |
| `forbidden` | 403 | Authenticated but not allowed — for example a User token on an `/admin` route. |
| `not_found` | 404 | No such resource, or a conditionally mounted route that is not mounted. |
| `method_not_allowed` | 405 | The path exists but not for this method. |
| `conflict` | 409 | A generic write conflict. |
| `internal_error` | 500 | Anything untyped. `WriteError` maps every unrecognised error to this code and logs the cause; the cause never reaches the response. |
| `service_unavailable` | 503 | A dependency is down. Readiness returns this when PostgreSQL cannot be pinged, with `details.postgres`. |
| `provider_unavailable` | 503 | A Dojah or Paystack timeout or 5xx. Retryable once the provider recovers. |
| `rate_limited` | 429 | Auth-shaped endpoints exceeded their rate window. |
| `idempotency_conflict` | 409 | An `Idempotency-Key` was reused with a different request body. |
| `destination_in_use` | 409 | Deleting a Destination a non-deleted Split Rule still targets. |
| `insufficient_funds` | 422 | A movement larger than the derived balance. |
| `over_allocated` | 422 | Activating Split Rules whose percentages would sum above 100%. |
| `no_available_funds` | 409 | Run Now against a User with no Remaining Salary and no rule left to allocate. Clients should show an empty state, not an error. |
| `rule_exists` | 409 | A second non-deleted Split Rule already targets one Destination. |

`no_available_funds`, `over_allocated`, and `insufficient_funds` are 409 or 422
rather than 400 because they are state conflicts, not malformed input.

## Request IDs and logs

- A well-formed client `X-Request-ID` (8–128 characters of letters, digits,
  `.`, `_`, `-`) is propagated; anything else is replaced with a random ID.
- Logs are single-line JSON on stdout and include `request_id`, method, path,
  status, response bytes, and duration.
- Logs deliberately exclude query strings, headers, request bodies, and response
  bodies. Raw identity data, account numbers, secrets, and tokens must never be
  logged.

## Provider ports and fakes

`internal/provider` defines the provider ports from ADR 0004 plus transactional
email:

- `VerificationProvider` — identity verification and verification webhooks.
- `PaymentProvider` — Salary Account provisioning, bank list, account
  resolution, Transfer initiation/lookup, and payment webhooks.
- `EmailProvider` — transactional email; Resend is the real adapter, and the
  fake records messages for tests.

`internal/providers` selects adapters once at process startup from
`VERIFICATION_PROVIDER`, `PAYMENT_PROVIDER`, and `EMAIL_PROVIDER`. Application
code receives only the interfaces. The deterministic fakes in
`internal/provider/fake` can queue results and errors, so later HTTP tests can
exercise failure, retry, and webhook paths without introducing another seam.

## Webhook secrets

Both webhook routes refuse a callback whose signature does not verify, before
the body is trusted. An empty secret leaves the route unmounted, so it can never
accept an unsigned event.

| Provider | Secret | Header | Scheme |
|---|---|---|---|
| Paystack | `PAYMENT_WEBHOOK_SECRET` | `x-paystack-signature` | HMAC-SHA512 over the raw body, published by Paystack |
| Dojah | `VERIFICATION_WEBHOOK_SECRET` | `X-Dojah-Signature` | HMAC-SHA256 over the raw body, **defined by PaySplit** |

### The Dojah signature is a PaySplit scheme, not Dojah's

Dojah publishes **no** webhook signature scheme. `X-Dojah-Signature` is a
keyed SHA-256 hex digest over the raw callback body, defined here so that a
forged callback cannot move a Verification Status and so that the check is not
a plaintext shared token that anyone who reads one delivery could replay.

That means **a real Dojah integration will not verify out of the box**: Dojah
sends no `X-Dojah-Signature` header, so every callback is refused with `401`
until Dojah is configured to send one. There is no second scheme to fall back
on — one scheme, deliberately. A rejected callback is logged at `warn` with
`reason` naming the header that was expected and the fact that the scheme is
PaySplit's, so the failure is diagnosable rather than silent.

If your Dojah integration cannot be configured to send the header, the endpoint
will reject its deliveries. That is the intended failure mode.

## Admin and Salary Pay-ins

There is one admin account and no admin self-signup. Set `ADMIN_EMAIL` and
`ADMIN_PASSWORD`; the service creates the account (or promotes the account with
that email) at startup. `POST /api/v1/admin/auth/login` issues an admin-scoped
token. A User token is rejected on `/admin` routes, and an admin token is
rejected on User routes.

Every authenticated admin action is written to `audit_logs` with the actor,
action, resource, redacted diff, IP, user agent, and request ID. Request bodies
are never stored.

Creating a Salary Pay-in requires an `Idempotency-Key` header and returns a
pending intent with a prefilled demo-bank link. Opening the link and completing
the test transfer sends the real `charge.success` webhook, which creates the
Salary Payment and triggers the automatic Split Execution. The Pay-in is marked
`confirmed` on that same event.

If the demo bank is unreliable, the **test-only** fallback
`POST /admin/pay-ins/{id}/simulate-credit` builds the same credit event, signs
it with the payment adapter, and runs it through the webhook handler. Its
response is labelled `"test_mode": true`, and the Pay-in records `test_mode`.
It is available only when a payment webhook secret is configured and the
payment adapter can sign events (the fake adapter can).

## Tests

```sh
go test ./...
```

HTTP integration tests are the primary seam: they start the real router, send
real HTTP requests, and use a real PostgreSQL database. They create an isolated
schema per test, apply the embedded migrations, and drop the schema afterwards.
Set `TEST_DATABASE_URL` (or `DATABASE_URL`) to run them:

```sh
TEST_DATABASE_URL='postgres://postgres:postgres@localhost:5432/paysplit_test?sslmode=disable' \
  go test ./...
```

Without a database URL those tests skip; CI always provides PostgreSQL.

### Sandbox smoke suite

`internal/sandbox` is the opt-in suite that exercises the **real** Dojah and
Paystack sandboxes: identity verification, Salary Account provisioning, the bank
list, account resolution, a happy-path Transfer, and a recorded payment callback
shape. Every other provider test runs against a fake adapter or a recorded
fixture; this is the only suite that would confirm the wire shapes against a
live provider.

It is gated on the environment and **skips cleanly when it is absent**, so
`go test ./...` stays green with no secrets configured. It runs only when both:

1. `SANDBOX_SMOKE=1` (or `true`) — the explicit opt-in. Without it the suite
   never reaches a provider, even if credentials are exported in your shell.
2. the credentials the provider under test needs — `DOJAH_APP_ID` and
   `DOJAH_APP_KEY` for Dojah, `PAYSTACK_SECRET_KEY` for Paystack.

```sh
SANDBOX_SMOKE=1 \
DOJAH_APP_ID=... DOJAH_APP_KEY=... \
PAYSTACK_SECRET_KEY=sk_test_... \
PAYMENT_WEBHOOK_SECRET=... \
SANDBOX_BVN=... SANDBOX_SELFIE_BASE64=... \
go test -v ./internal/sandbox
```

A run with credentials alone still attempts a real Transfer: it pays the Salary
Account it provisions in the sandbox. Name a specific beneficiary instead with
`SANDBOX_TRANSFER_ACCOUNT_NUMBER`, `SANDBOX_TRANSFER_BANK_CODE`, and
`SANDBOX_TRANSFER_ACCOUNT_NAME`. `DOJAH_BASE_URL`, `PAYSTACK_BASE_URL`, and
`PAYMENT_WEBHOOK_SECRET` are read as elsewhere in the configuration.

**The Dojah base URL default is unverified.** `DefaultDojahBaseURL` in
`internal/providers/dojah.go` is `https://sandbox.dohah.com`. It has never been
resolved or called against a live Dojah API, and no sandbox credentials were
available to confirm it, so it may be a misspelling of Dojah's real host. It is
left as written rather than replaced with a plausible guess: a wrong-but-
plausible hostname fails as a confusing connection error, while an obviously
unverified one is a signal. If it is wrong the symptom is a DNS "no such host"
error on every Dojah call, before any request reaches Dojah. Confirm the host
against Dojah's own documentation, or set `DOJAH_BASE_URL` to the correct
endpoint, before the first real run.

The suite refuses a `sk_live_` secret key rather than skipping on it: it
initiates real transfers, so a live key is a misconfiguration, not an absence.
Nothing sensitive is committed — every value comes from the environment.

CI runs the same command on every push and pull request with `SANDBOX_SMOKE=1`
set. Where the sandbox secrets are not configured the tests report why they
skipped and the job stays green; where they are configured, the same command
exercises the sandboxes.

## Migrations

SQL files live in `migrations/` and are embedded in the binary by
`migrations/migrations.go`. The service applies them on startup unless
`DB_MIGRATE_ON_START=false`. Add files using golang-migrate naming:

```
migrations/000002_description.up.sql
migrations/000002_description.down.sql
```

Files in `migrations/` are embedded by `//go:embed *.sql`, so a `.sql` file
placed there is treated as a migration. Operational SQL that is not a migration
belongs in `scripts/`.

### Migration 000019 and duplicate funded Allocations

`000019_run_now_double_allocation_backstop` adds
`split_allocations_one_funding_idx`, a unique index over
`(split_rule_id, salary_payment_id)` restricted to funded Allocations. It is a
plain `CREATE UNIQUE INDEX`, not `CONCURRENTLY`, because golang-migrate runs
each migration inside a transaction and `CONCURRENTLY` cannot run in one.

That matters if an environment **already holds two funded Allocations for one
(Split Rule, Salary Payment) pair** — two Run Now calls that both got past the
advisory lock. Such an environment fails the migration and the deploy is stuck
until the duplicates are resolved. The migration checks for that before building
the index and fails with a message naming every offending pair, its fundings,
and the Allocation IDs, rather than failing obscurely on a unique violation.

Resolving a double funding is a human decision — both Allocations may have moved
real money — so nothing here deletes rows automatically. To list the conflicts:

```sh
psql "$DATABASE_URL" -f scripts/duplicate-funded-allocations.sql
```

The script is read-only. Once the pairs are resolved by hand, re-run the
migration; `SELECT split_allocations_assert_single_funding();` re-runs the same
check on its own.

## Container

```sh
docker build -t paysplit-api .
docker run --rm -p 8080:8080 \
  -e DATABASE_URL='postgres://...' \
  paysplit-api
```

## Tool-choice writeup

**Language & framework**: Go 1.27 + Chi router. Chosen for its static typing,
excellent concurrency model, and single-binary deployment. No runtime
dependencies beyond the Go standard library and a few well-maintained packages
(migrate for DB migrations, chi for routing, jwt for auth, pgx for PostgreSQL).

**Database**: Neon PostgreSQL (free tier) for production hosting. Migrations
managed by golang-migrate. Chosen for its reliable free tier, pgvector
compatibility, and auto-scaling. Alternative: Render PostgreSQL.

**Payments**: Paystack test mode. Chosen for its well-documented sandbox, DVA
(test-mode virtual account) support, and free tier. Alternative: Flutterwave,
Mono/Okra for bank linking, or Stripe test mode.

**KYC**: Dojah sandbox for Nigeria (BVN/NIN + liveness). Chosen for its free
tier and straightforward API for identity + selfie verification. Alternative:
Stripe Identity, Persona, Didit, or Sumsub for international jurisdictions.

**OpenAPI**: Manual YAML 3.0 specification (`openapi.yaml`). Generated from the
existing handler signatures and validated against the PRD spec. Swagger UI served
at `/docs`, served by the API itself: `openapi.yaml` and the Swagger UI page are
embedded into the binary at build time, so the container image serves them with
no external file server. A contract drift test in `internal/httpapi` compares
the spec against the routes the router actually registers, so the spec cannot
quietly fall behind the code. The Postman collection is a build-time artefact
generated by `openapi-to-postmanv2` and committed rather than served, because
it is a client-side convenience, not part of the runtime surface.

**Deployment**: Render (free tier) for the API + worker combined into one
service. Neon PostgreSQL for the database. Chosen for zero-config free tier,
automatic SSL, and seamless CI integration. Alternative: Vercel, Netlify, or
Railway.

**Tooling**: `go test ./...` for unit and integration tests;
`go vet ./...` for static analysis; `docker` for containerization; `make`
targets for common operations (run, migrate, test). CI: GitHub Actions runs
`go test -race -count=1 ./...` against a Postgres service container.

**Trade-offs**: Priorified correctness and money handling over breadth. The
single-service architecture (HTTP API + background worker in one process)
simplifies deployment and debugging for the timebox, at the cost of not
separating the worker into a distinct process. Fake providers in
`internal/provider/fake` deterministicise the test suite, eliminating
network dependencies while exercising all state machines.