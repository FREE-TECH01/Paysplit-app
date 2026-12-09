# CLAUDE.md

PaySplit backend: a single Go service (Chi + pgx + PostgreSQL) that routes
confirmed Salary Payments into Wallets and Beneficiaries per Split Rules, with
real Dojah/Paystack adapters and deterministic fakes for tests.

## Commands

```sh
go vet ./...
TEST_DATABASE_URL='postgres://postgres:postgres@localhost:5432/paysplit_test?sslmode=disable' go test -race -count=1 ./...
DATABASE_URL='postgres://postgres:postgres@localhost:5432/paysplit?sslmode=disable' go run ./cmd/api
```

Integration tests skip cleanly without `TEST_DATABASE_URL`; CI always provides
PostgreSQL. Full config, the sandbox smoke suite, and the demo script: README.

## Invariants

These hold everywhere; a change that breaks one is a design change, so surface
it to the user first.

- **Language**: `GLOSSARY.md` is the mandatory vocabulary for code, tests,
  docs, and API surface. Each term lists words to avoid — use the defined term.
- **ADRs**: `docs/adr/` is the source of truth for design decisions. Read the
  relevant ADR before touching money, providers, the job queue, the ledger, or
  split execution.
- **Money**: integer kobo with an explicit currency; percentage allocations
  floor to the kobo (ADR 0002).
- **Ledger**: append-only double-entry Journal Entries; balances are derived
  from Postings, corrections are reversal entries (ADR 0006).
- **Providers**: application code sees only the `internal/provider` interfaces;
  `internal/providers` selects adapters once at startup; deterministic fakes
  live in `internal/provider/fake` (ADR 0004).
- **API contract**: `openapi.yaml` is the contract.
  `internal/httpapi/contract_test.go` fails when the router and the spec
  disagree, so every route change lands in both. The Dojah webhook signature
  is a PaySplit scheme, not Dojah's — README, "Webhook secrets".
- **Migrations**: golang-migrate pairs in `migrations/`, embedded via
  `//go:embed *.sql` — a `.sql` file there is treated as a migration.
  Operational SQL belongs in `scripts/`. Each migration runs in a transaction,
  so DDL here is transaction-safe only (no `CONCURRENTLY`).
- **Logs**: single-line JSON; secrets, tokens, identity data, account numbers,
  and request/response bodies stay out of them.

## Tests

HTTP integration tests are the primary seam: start the real router, send real
requests against a real PostgreSQL database (isolated schema per test, embedded
migrations, dropped after). Add behaviour there; unit tests cover pure logic.

## Pointers

- `README.md` — env vars, production safety gates, webhook secrets, sandbox
  smoke suite, Postman regeneration, migration 000019 pre-flight, demo script.
- `docs/spec/paysplit-backend.md`, `docs/prd/paysplit-backend.md` — what to
  build and why; consult before changing behaviour.
- `.scratch/paysplit-backend/issues/` — tracer-bullet tickets with blocking
  edges; the record of what has been built and what remains.