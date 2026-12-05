# PaySplit Backend — Product Requirements Document

**Status:** Draft for implementation
**Owner:** Backend
**Timebox:** 3 days
**Companion documents:** `GLOSSARY.md`, ADRs `0001`–`0007`

---

## Problem Statement

People who are paid monthly usually distribute that money by hand: a transfer to a parent, a transfer to a sibling, a transfer into savings, and whatever is left for spending. Doing this manually every month is easy to forget, easy to get wrong, and leaves no reliable record. The result is inconsistent saving, missed obligations, and poor visibility into where the salary actually went.

The backend problem is harder than the user-facing one. PaySplit must move real money through third-party providers that fail, retry, and call back asynchronously. It must never pay a beneficiary twice, never lose or invent a kobo, never double-run a split for the same salary payment, and always be able to explain every balance it reports. It must also protect identity data, enforce authorization on every endpoint, and remain usable by a separate web and mobile team that has only the API contract to work from.

This PRD covers the backend API and core engine only. There is no UI in scope.

## Solution

Build a secure, documented, deployed HTTP API in Go that:

1. Registers and authenticates users with email/password, short-lived access tokens, and rotating refresh sessions.
2. Verifies Nigerian users through Dojah (BVN or NIN plus a selfie/liveness check) and gates all money movement on approval.
3. Provisions a dedicated Paystack test-mode Salary Account (DVA) per verified user.
4. Lets users manage Wallets, Beneficiaries, and Split Rules (fixed amount or percentage, with priority).
5. Receives salary into the Salary Account and executes a Split Execution automatically when the salary payment is confirmed by webhook.
6. Supports a manual **Run Now** against the oldest Salary Payment that still has unallocated funds.
7. Records every movement in an append-only, double-entry Ledger whose balances are derived, never mutated in place.
8. Sends Beneficiary transfers through Paystack idempotently, retries transient failures safely, reconciles against provider state, and never double-pays.
9. Exposes transaction history, balances, receipts, and CSV statements.
10. Raises in-app notifications and transactional email through a transactional outbox.
11. Gives Admins a separate login and a small surface for inspecting users and initiating test salary pay-ins.
12. Ships an OpenAPI contract, Postman collection, tests, a live URL, and a README/tool-choice writeup.

The guiding principle is: **prefer a smaller, correct, well-built API over a large, broken one.**

---

## User Stories

### Account and authentication

1. As a new user, I want to register with my name, email, and password, so that I can start configuring my salary split.
2. As a new user, I want to receive a verification email, so that I can prove I own my email address.
3. As a new user, I want to resend the verification email if it expires or never arrives, so that I am not locked out of onboarding.
4. As a user, I want to log in with my email and password, so that I can access my account from the web or mobile client.
5. As a user, I want a short-lived access token and a rotating refresh token, so that a stolen access token has a limited window of usefulness.
6. As a user, I want my refresh token to rotate on every use, so that replay of an old refresh token is detected and the session is revoked.
7. As a user, I want to log out and revoke my current session, so that a shared or lost device cannot keep using my account.
8. As a user, I want to request a password reset by email, so that I can recover access if I forget my password.
9. As a user, I want password reset tokens to expire and be single-use, so that an old email cannot be used to take over my account.
10. As a user, I want to see and update my profile, so that my contact details stay current.
11. As a user, I want to change my password while authenticated, so that I can rotate a compromised credential.
12. As a user, I want a JSON export of my data, so that I can take my information with me.
13. As a user, I want new-login and security-sensitive changes to trigger an alert, so that I notice unauthorized access.

### KYC and eligibility

14. As an unverified user, I want to start KYC with either my BVN or my NIN, so that I can verify using the identifier I have.
15. As an unverified user, I want to submit a selfie with my identifier, so that identity and liveness are checked in one flow.
16. As an unverified user, I want to see my verification status and the reason for any failure, so that I know what to do next.
17. As an unverified user, I want a retryable failure to let me try again up to three times, so that a blurry photo or typo does not permanently block me.
18. As an unverified user, I want a terminal rejection to be clearly distinguished from a retryable failure, so that I do not waste attempts.
19. As an unverified user, I want to configure Wallets, Beneficiaries, and draft Split Rules, so that I can prepare before verification completes.
20. As an unverified user, I want activation, salary receipt, and disbursement to be blocked with a clear `kyc_required` error, so that I understand why money cannot move yet.
21. As a verified user, I want a KYC tier that unlocks a Salary Account and disbursement within configured limits, so that I can use the product fully.
22. As a verified user, I want per-transaction and daily limits enforced, so that a compromised account cannot drain everything at once.
23. As a user, I want my BVN/NIN and selfie discarded after verification, so that my raw identity data is not retained by PaySplit.
24. As a user, I want only a masked identifier and a hash stored, so that even a database leak does not expose my full identity number.
25. As a user, I want asynchronous verification results delivered by webhook to update my status, so that pending checks resolve without me refreshing.

### Salary Account

26. As a verified user, I want a dedicated Salary Account provisioned automatically, so that my employer can pay my salary into it.
27. As a verified user, I want to see the account number, account name, and bank name, so that I can share them with my employer.
28. As a verified user, I want to trigger provisioning again if it failed, so that a transient provider error does not leave me stuck.
29. As a verified user, I want to set my expected salary day, so that PaySplit can remind me before payday.
30. As a verified user, I want to see my Salary Account balance, so that I know how much unallocated salary I have.
31. As a verified user, I want salary credits to be detected by a signed provider webhook, so that my split runs without manual intervention.
32. As a verified user, I want duplicate salary webhooks to be ignored, so that my salary is not credited twice.

### Wallets, Beneficiaries, and Split Rules

33. As a user, I want to create a Wallet with a name, category, optional target, and description, so that I can earmark savings for a purpose.
34. As a user, I want to list and inspect my Wallets, so that I can see what I have set up.
35. As a user, I want to update a Wallet, so that I can rename it or change its target.
36. As a user, I want to delete a Wallet only when its balance is zero and no rule uses it, so that funds and rules are never orphaned.
37. As a user, I want to return a Wallet's balance to my Salary Account, so that I can empty a Wallet before deleting it.
38. As a user, I want to add a Beneficiary with a bank, account number, category, and narration, so that I can pay someone repeatedly.
39. As a user, I want PaySplit to resolve and confirm the Beneficiary's account name, so that I do not send money to the wrong person.
40. As a user, I want my Beneficiary account number stored encrypted and shown masked, so that my recipients' details are protected.
41. As a user, I want to list, inspect, update, and soft-delete Beneficiaries, so that I can maintain my recipient list.
42. As a user, I want Beneficiary deletion blocked while a rule uses it, so that a split cannot fail because its destination disappeared.
43. As a user, I want to create a Split Rule that sends a fixed amount to a Wallet or Beneficiary, so that a known obligation is paid exactly.
44. As a user, I want to create a Split Rule that sends a percentage of my Salary Payment, so that my allocation scales with my salary.
45. As a user, I want to give rules a priority, so that the order of allocation is deterministic when funds are tight.
46. As a user, I want only one non-deleted rule per destination, so that the destination's allocation is unambiguous.
47. As a user, I want to activate, pause, resume, and delete rules, so that I can control when they apply.
48. As a user, I want activation rejected if active percentage rules exceed 100%, so that I cannot configure an impossible split.
49. As a user, I want fixed rules allowed alongside a 100% percentage set, with a warning that they may be skipped, so that I can express conditional obligations.
50. As a user, I want the API to reject invalid combinations (fixed and percentage together, wrong destination fields), so that bad rules never reach execution.

### Automatic and manual execution

51. As a user, I want a confirmed Salary Payment to trigger exactly one automatic Split Execution, so that my split runs reliably once per salary.
52. As a user, I want no execution created when I have no active rules, so that my salary simply remains unallocated.
53. As a user, I want rules evaluated in deterministic priority order, so that the same inputs always produce the same result.
54. As a user, I want percentage amounts floored to the kobo, so that rounding never creates money.
55. As a user, I want fixed rules that cannot be fully funded to be skipped rather than partially paid, so that obligations are all-or-nothing.
56. As a user, I want any leftover kobo to stay in my Salary Account, so that nothing is lost.
57. As a user, I want an execution to report `successful`, `partially_completed`, `failed`, or `pending`, so that I know the outcome at a glance.
58. As a user, I want an all-skipped execution to be `failed` with `insufficient_funds`, so that a no-op is not reported as success.
59. As a user, I want to trigger Run Now, so that I can allocate unallocated salary without waiting for the next pay cycle.
60. As a user, I want Run Now to use the oldest Salary Payment with remaining funds, so that percentage rules have an unambiguous base.
61. As a user, I want Run Now to skip rules already satisfied for that Salary Payment, so that I do not double-allocate.
62. As a user, I want Run Now to retry skipped or failed rules if funds are now available, so that a temporary shortfall can be corrected.
63. As a user, I want Run Now to return `409 no_available_funds` when nothing is left, so that the client can show a clear empty state.
64. As a user, I want concurrent Run Now requests to be safe, so that two taps cannot double-disburse.

### Ledger, transfers, and reconciliation

65. As a user, I want every financial movement recorded as a balanced Journal Entry, so that the books always reconcile.
66. As a user, I want balances derived from Postings, so that reported balances can always be traced to immutable entries.
67. As a user, I want a committed Beneficiary transfer to leave my Salary Account immediately, so that available salary reflects money already committed.
68. As a user, I want a failed transfer to return the committed amount to my Salary Account, so that a provider failure does not lose my money.
69. As a user, I want provider fees absorbed by PaySplit in v1, so that my allocation is exactly what I configured.
70. As a user, I want transfers retried only for transient failures, so that a bad account number is not retried forever.
71. As a user, I want retries to reuse the same idempotency reference, so that a retry can never pay twice.
72. As a user, I want terminal failures surfaced with an actionable reason, so that I can fix the beneficiary and retry manually.
73. As a user, I want pending and uncertain transfers reconciled against Paystack, so that a missed webhook does not leave money in limbo.
74. As a user, I want reconciliation mismatches recorded and alerted, so that an operator can investigate.
75. As a user, I want duplicate webhook deliveries ignored by event ID, so that callbacks are safe to replay.

### History, receipts, and statements

76. As a user, I want paginated, filterable transaction history, so that I can find a specific movement.
77. As a user, I want transaction detail with source, destination, amount, currency, status, and provider reference, so that I can understand any movement.
78. As a user, I want a receipt for a disbursement, so that I have a record I can share.
79. As a user, I want a CSV statement for a date range with opening and closing balances, so that I can reconcile my account.
80. As a user, I want the statement period capped at twelve months, so that exports stay fast and bounded.
81. As a user, I want an HTML receipt view, so that I can read a receipt without downloading a file.

### Notifications

82. As a user, I want a welcome and email-verification message, so that I can complete onboarding.
83. As a user, I want a verification-result email, so that I know whether I passed KYC.
84. As a user, I want a salary-received notification, so that I know my split is starting.
85. As a user, I want a receipt per disbursement, so that every payment is documented.
86. As a user, I want a failed-transfer alert, so that I can act quickly.
87. As a user, I want a split completed, partial, or failed notification, so that I know the outcome.
88. As a user, I want an insufficient-funds notification, so that I understand why a rule was skipped.
89. As a user, I want an upcoming-split reminder, so that I can adjust rules before payday.
90. As a user, I want a monthly split summary, so that I can review the month.
91. As a user, I want to mute optional alerts while still receiving mandatory security and compliance notices, so that I stay informed without noise.
92. As a user, I want notifications deduplicated per event, recipient, and channel, so that retries do not spam me.

### Admin and operations

93. As an admin, I want a separate login that issues an admin-scoped token, so that customer and admin access are not mixed.
94. As an admin, I want to list and search users and inspect a user's detail, so that I can support them.
95. As an admin, I want to view platform salary transactions, so that I can investigate a split.
96. As an admin, I want to initiate a test salary pay-in to a user's Salary Account, so that I can demonstrate the end-to-end flow.
97. As an admin, I want to list and inspect pay-ins, so that I can track confirmation.
98. As an admin, I want to update my profile and password, so that I can maintain my own account.
99. As an operator, I want health and readiness endpoints, so that the platform can monitor the service.
100. As an operator, I want an authenticated internal tick endpoint, so that an external cron can wake the job worker.
101. As an operator, I want structured logs, request IDs, and audit records, so that incidents can be traced.
102. As an API consumer, I want an OpenAPI spec, Swagger UI, Postman collection, and curl examples, so that I can integrate without asking questions.
103. As an API consumer, I want consistent errors, pagination, money representation, and idempotency semantics, so that client code is predictable.
104. As an API consumer, I want stable status enums and timestamps, so that I can render state reliably.

---

## Polishing Requirements

These are end-of-build checks, not new scope. They should be completed after the core flows work.

- Every error path returns the standard envelope with a stable code, a human message, optional details, and a request ID.
- Every list endpoint has deterministic ordering and cursor pagination; empty pages are valid and documented.
- Every money field is an integer minor unit plus an explicit currency; no endpoint ever emits a float for money.
- All timestamps are RFC 3339 UTC; display timezone handling is documented for clients.
- Swagger UI matches the committed OpenAPI file, and every documented endpoint is exercisable.
- The Postman collection covers auth, KYC, salary account, wallets, beneficiaries, rules, Run Now, transactions, statements, notifications, admin pay-in, and webhooks.
- The README has a five-minute local setup, environment-variable table, migration command, test command, and deployment notes.
- Seed data and a demo script produce a complete flow: register → verify → provision → create destinations and rules → admin pay-in → automatic split → history/receipt/statement.
- All provider failures produce actionable errors rather than 500s where the cause is known.
- Logs never contain raw BVN/NIN, selfies, account numbers, passwords, tokens, or full provider payloads with PII.
- Rate limits return `429 rate_limited` with a retry hint.
- The health endpoint is cheap; readiness checks the database.
- Unused code, dead flags, and TODOs that affect behavior are removed or documented.
- The demo runs within 3–5 minutes and does not depend on manual database edits.

---

## Implementation Decisions

### Architecture

- **Modular monolith** in Go, deployed as one service that runs both the HTTP API and a background worker.
- **Chi** for routing, **pgx** for PostgreSQL, **sqlc** for typed SQL, **golang-migrate** for migrations, **OpenAPI** as the contract.
- Providers sit behind ports: `VerificationProvider` and `PaymentProvider`. Core packages (ledger, split engine, scheduler) never import a provider SDK.
- A region router selects the KYC adapter from the user's country; v1 ships only the Nigeria/Dojah adapter.
- Background work uses a PostgreSQL `jobs` table with `FOR UPDATE SKIP LOCKED`, advisory-lock scheduler leadership, and an external cron ping. No Redis.

### Money

- NGN only in v1. All amounts are integer kobo in `BIGINT`; currency is explicit on every record and response.
- No floating-point money anywhere.
- Percentages are stored as basis points. Allocation is `floor(amount * bps / 10000)`.
- Leftover kobo stays in the Salary Account.
- Fixed rules are all-or-nothing: if the full amount is unavailable, the allocation is skipped.

### Authentication and sessions

- Passwords hashed with Argon2id.
- 15-minute access JWT, 30-day refresh token.
- Refresh tokens are random, stored only as a hash in a `Session` row, and rotated on every use.
- Reuse of a rotated refresh token revokes the session and raises a security alert.
- Email verification and password reset use single-use, expiring, hashed tokens.
- All protected routes require a bearer token; all repository queries are scoped by `user_id`.
- Admin routes require an admin-scoped token from a separate admin login; there is no admin self-signup.

### KYC

- Provider: Dojah sandbox.
- Combined identity + liveness via `POST /api/v1/kyc/{bvn|nin}/verify` with the identifier and a base64 selfie.
- Approval requires identity found and a selfie match at or above the configured threshold (default 90).
- Status mapping: `approved`, `action_required` (retryable, max 3 attempts), `rejected` (terminal), `pending_review` (provider pending), `provider_unavailable` (timeout/5xx, retry later).
- Store only the masked identifier, a SHA-256 hash, the provider reference, and the result. Raw identifier and selfie are discarded after the call.
- A Dojah webhook updates pending results; events are deduplicated by provider reference.
- KYC tiers: `unverified` (configure only, limit 0) and `verified` (Salary Account, activation, disbursement).
- Default verified limits: NGN 500,000 per transaction and NGN 2,000,000 per day, configurable.

### Salary Account and salary payments

- Paystack test-mode DVA, `preferred_bank: "test-bank"`.
- Salary Account statuses: `pending`, `active`, `failed`, `disabled`.
- Provisioning is retried by a job; a failed account can be re-provisioned.
- Salary credits are confirmed by signed `charge.success` webhook and recorded as Salary Payments.
- The **Salary Payment provider reference is the idempotency unit**. One automatic Split Execution per Salary Payment, enforced by a unique constraint.
- A Pay Cycle is the calendar month used only for display and reporting; it never triggers execution.
- Salary Payment tracks `amount_minor`, `allocated_minor`, and `remaining_minor`, with a database check that they reconcile.

### Split rules

- A rule targets exactly one destination: a Wallet or a Beneficiary.
- A rule uses exactly one method: `fixed` (amount in kobo) or `percentage` (basis points).
- Priority is 1–10; ordering is priority, then creation time, then ID.
- Lifecycle: `draft` → `active` ⇄ `paused` → `deleted`.
- At most one non-deleted rule per destination.
- Activation rejects a set whose active percentage rules sum above 100% with `422 over_allocated`.
- Fixed rules do not count toward the percentage cap; they are evaluated at execution and skipped if unfunded.
- A 100% percentage set plus a fixed rule is allowed, with a warning that the fixed rule may be skipped.

### Split engine

- Automatic execution is triggered by the confirmed Salary Payment webhook.
- If there are no active rules, no Split Execution is created and the full amount remains unallocated.
- Each execution snapshots the salary amount, rule name, method, value, priority, and destination.
- Rules are evaluated deterministically. Percentage amounts are computed on the Salary Payment amount and floored.
- Wallet allocations are internal Ledger moves; only Beneficiary allocations create external transfers.
- Execution statuses:
  - `successful`: every applicable active rule succeeded.
  - `partially_completed`: at least one succeeded and at least one was skipped or failed.
  - `failed`: nothing succeeded and at least one rule failed or was skipped; an all-skipped run is `failed` with `insufficient_funds`.
  - `pending`: at least one transfer is in flight or retrying; finalize when all settle.
- Run Now selects the oldest Salary Payment with `remaining_minor > 0`, excludes rules with a successful or pending allocation for that payment, and may retry skipped or failed rules if funds are available. It creates a separate manual execution. No funds returns `409 no_available_funds`.
- Concurrency is controlled so simultaneous webhook delivery or Run Now calls cannot double-allocate.

### Ledger

The Ledger is the only source of truth. Balances are derived by summing Postings; there is no mutable balance column.

Chart of accounts:

| Account | Type |
|---|---|
| `PROVIDER_SETTLEMENT` | asset |
| `SALARY_ACCOUNT:{userId}` | liability |
| `WALLET:{walletId}` | liability |
| `TRANSFERS_PAYABLE` | liability |
| `FEE_REVENUE` | revenue |
| `PROVIDER_FEE_EXPENSE` | expense |
| `SUSPENSE` | liability |

Posting rules:

| Event | Debit | Credit |
|---|---|---|
| Salary receipt | `PROVIDER_SETTLEMENT` | `SALARY_ACCOUNT:{user}` |
| Wallet allocation | `SALARY_ACCOUNT:{user}` | `WALLET:{wallet}` |
| Transfer initiated | `SALARY_ACCOUNT:{user}` | `TRANSFERS_PAYABLE` |
| Transfer succeeded | `TRANSFERS_PAYABLE` | `PROVIDER_SETTLEMENT` |
| Transfer failed | `TRANSFERS_PAYABLE` | `SALARY_ACCOUNT:{user}` |
| Provider fee (platform-borne) | `PROVIDER_FEE_EXPENSE` | `PROVIDER_SETTLEMENT` |
| Wallet Return | `WALLET:{wallet}` | `SALARY_ACCOUNT:{user}` |

- `ledger_postings` is insert-only. A deferred constraint trigger rejects any Journal Entry whose debits and credits differ at commit.
- A unique business reference makes posting idempotent; corrections are new reversal entries, never edits.
- A committed Beneficiary transfer is debited from the Salary Account immediately and held in `TRANSFERS_PAYABLE` until settled.
- Provider fees are platform-borne in v1, so the user's allocation is exact.

### Transfers, retries, and reconciliation

- Every Transfer has a stable provider reference generated once and reused on every retry.
- Automatic retries only for transient failures: timeout, provider 5xx, and retryable provider reasons.
- Backoff: 1 minute, 5 minutes, 15 minutes, 1 hour; maximum 5 attempts.
- Terminal failures (invalid account, duplicate, provider balance) require a manual retry after the user fixes details.
- A reconciliation job polls pending and uncertain transfers every 5 minutes and DVA credits every 15 minutes.
- Mismatches create a `reconciliation_issues` row and an alert.
- Paystack test transfers always succeed, so the failure state machine is tested with a fake adapter; the real adapter covers the happy path.
- Webhooks verify the Paystack HMAC, deduplicate event IDs, and reject replays.

### Idempotency and errors

- `Idempotency-Key` is required on Run Now, admin pay-in, transfer retry, and Wallet Return.
- Keys are stored with user, route, request hash, and response for 24 hours.
- Same key with a different body returns `409 idempotency_conflict`.
- Same key with the same body replays the stored response with `Idempotent-Replayed: true`.
- Error envelope:

```json
{
  "error": {
    "code": "insufficient_funds",
    "message": "The Salary Payment does not have enough unallocated funds.",
    "details": {},
    "request_id": "..."
  }
}
```

- Stable codes include `validation_error`, `unauthorized`, `forbidden`, `not_found`, `conflict`, `kyc_required`, `insufficient_funds`, `over_allocated`, `rule_exists`, `destination_in_use`, `idempotency_conflict`, `rate_limited`, and `provider_unavailable`.

### API conventions

- Base path `/api/v1`.
- Bearer auth; JSON request and response bodies.
- Money is `{ "amount_minor": 60000000, "currency": "NGN" }` or an explicit `amount_minor` plus `currency` field.
- Cursor pagination for transaction and activity lists.
- All timestamps RFC 3339 UTC.
- OpenAPI-first: the committed spec is the source for Chi server types and strict validation; Swagger UI is served at `/docs`; the Postman collection is generated from the spec.

### Beneficiary lookup

- On create and update, call Paystack `/bank/resolve` with account number and bank code.
- Require a successful resolution; store the resolved account name and return it for confirmation.
- Store the full account number encrypted with AES-256-GCM and return only a masked value.
- Cache the Paystack bank list and validate bank codes.

### Notifications and email

- Resend for transactional email; Mailtrap for local tests if needed.
- Transactional outbox: notification rows are written in the same transaction as the business event.
- A worker sends pending notifications with an idempotency key.
- In-app notifications live in the same table.
- Mandatory notices ignore preferences; optional alerts can be muted.
- Deduplicate by event key, recipient, and channel.

Event matrix:

| Event | Email | In-app | Class |
|---|---|---|---|
| Welcome / verify email | yes | yes | mandatory |
| Verification result | yes | yes | mandatory |
| Salary received | yes | yes | optional |
| Receipt per disbursement | yes | yes | mandatory |
| Failed transfer | yes | yes | mandatory |
| Split completed / partial / failed | no | yes | optional |
| Insufficient funds | no | yes | optional |
| Upcoming split reminder | no | yes | optional |
| Monthly split summary | yes | yes | optional |
| New login / security alert | no | yes | mandatory |

### Admin

- One `admin` role, seeded via migration or environment variables; no self-signup.
- Separate `/admin/auth/login` issues an admin-scoped token.
- Admin endpoints: list/search users, user detail, platform salary transactions, create pay-in, list/detail pay-ins, own profile/password.
- Admin pay-in creates a `SalaryPayIn` intent, attempts the test demo-bank adapter or returns a prefilled demo-bank link, and relies on the real `charge.success` webhook to create the Salary Payment and trigger the split.
- If demo-bank automation is unreliable, a documented test-only `POST /admin/pay-ins/{id}/simulate-credit` emits a signed event through the same webhook handler, clearly labelled `test_mode`.

### Jobs and scheduler

Automatic execution stays webhook-driven. The scheduler handles reminders, retries, reconciliation, and summaries.

- Retry due transfers: every 1 minute.
- Reconcile pending transfers: every 5 minutes.
- Reconcile DVA credits: every 15 minutes.
- Expected-salary reminder: daily at 08:00 Africa/Lagos.
- Monthly split summary: 1st of the month.
- Retry pending Salary Account provisioning: hourly.
- Expire idempotency keys and sessions: daily.
- Send outbox notifications: continuous.
- Reconcile Ledger against provider: daily.

### Security, privacy, and audit

- Encrypt BVN/NIN and Beneficiary account numbers at rest with AES-256-GCM; store masked display values.
- Never log raw identifiers, selfies, account numbers, secrets, or tokens.
- Scope every repository query by `user_id`; admin routes use a separate role check.
- `audit_logs` records actor, action, resource, redacted diff, IP, user agent, and request ID for logins, rule changes, disbursements, verification results, and admin actions.
- Rate-limit auth, password reset, verification, Run Now, and transfer endpoints.
- Verify Paystack and Dojah webhook signatures; deduplicate and reject replayed events.
- Include a JSON user data export endpoint. Account deletion is deferred and documented.

### Module boundaries

- **Config** — environment parsing and production safety checks.
- **Domain** — money, statuses, entities, errors.
- **Store** — typed SQL queries and transactions.
- **Ledger** — chart of accounts, balanced posting, derived balances.
- **Split engine** — rule validation, deterministic allocation, execution state.
- **Transfers** — provider calls, state machine, retries, reconciliation.
- **Auth** — registration, login, tokens, sessions, password reset, email verification.
- **KYC** — provider adapter, status mapping, retention rules.
- **Salary** — account provisioning, payment ingestion, balances.
- **Wallets / Beneficiaries / Rules** — CRUD, guards, lookup.
- **Notifications** — outbox, templates, preferences, dispatch.
- **Admin** — admin auth and inspection/pay-in surface.
- **Jobs** — queue, scheduler, workers.
- **HTTP API** — routing, middleware, validation, error mapping, OpenAPI.

### API surface

```
auth          POST /auth/register | verify-email | resend-verification | login | refresh | logout | forgot-password | reset-password
me            GET/PATCH /me, POST /me/export
kyc           POST /kyc/start | /kyc/verify | /kyc/retry, GET /kyc/status
salary        GET /salary-account, POST /salary-account/provision, PATCH /salary-account/expected-date, GET /salary-account/balance
wallets       GET/POST /wallets, GET/PATCH/DELETE /wallets/{id}, GET /wallets/{id}/transactions
beneficiaries GET/POST /beneficiaries, GET/PATCH/DELETE /beneficiaries/{id}, POST /beneficiaries/lookup
rules         GET/POST /split-rules, GET/PATCH/DELETE /split-rules/{id}, POST /split-rules/{id}/activate | pause | resume
splits        POST /splits/run-now, GET /splits, GET /splits/{id}
transactions  GET /transactions, GET /transactions/{id}, GET /transactions/{id}/receipt
statements    GET /statements?from=&to=&format=csv
notifications GET /notifications, POST /notifications/{id}/read, GET/PATCH /notification-preferences
admin         POST /admin/auth/login, GET /admin/users, GET /admin/users/{id}, GET /admin/salary-transactions, POST /admin/pay-ins, GET /admin/pay-ins, GET /admin/pay-ins/{id}, GET/PATCH /admin/me, POST /admin/me/password
webhooks      POST /webhooks/paystack, POST /webhooks/dojah
ops           GET /healthz, GET /readyz, POST /internal/tick
```

---

## Testing Decisions

Good tests assert external behavior: HTTP status, error code, persisted state, Ledger balances, and provider call counts. They do not assert private function names or internal query shapes.

### Unit tests

- **Money and rounding** — percentage floor, basis-point boundaries, no float drift.
- **Split engine** — priority order, fixed skip behavior, percentage base, all-skipped failure, partial success, no-rule no-op, over-allocation rejection, remainder retention.
- **Ledger** — balanced entry acceptance, unbalanced rejection, idempotent reference, derived balance math, reversal behavior.
- **Transfer state machine** — transient vs terminal classification, backoff schedule, max attempts, same reference across retries, manual retry rules.
- **Auth** — password hashing, token expiry, refresh rotation, reuse detection, reset token single use.
- **KYC mapping** — provider response to normalized status, retry limit, retention fields.
- **Idempotency** — same key/same body replay, same key/different body conflict.
- **Webhooks** — signature verification, event deduplication, replay rejection.

### Integration tests

Run against a real PostgreSQL instance in GitHub Actions.

- Register → verify email → login → refresh → logout.
- KYC start/verify → approved → Salary Account provisioned.
- Create Wallet, Beneficiary, and Rules → activate → over-allocation rejected.
- Admin pay-in confirmed → Salary Payment created → automatic execution → Ledger balances reconcile.
- Run Now on the oldest payment → excluded satisfied rules → retry of skipped rule.
- Duplicate salary webhook → one Salary Payment and one automatic execution.
- Concurrent Run Now → no double allocation.
- Transfer success and failure → `TRANSFERS_PAYABLE` clears correctly.
- Wallet Return → Wallet balance zero → deletion allowed.
- Statement export → opening/closing balances match the Ledger.
- Notification outbox → deduplicated per event/recipient/channel.
- Admin authorization → user token rejected on admin routes.

### End-to-end anchor

One integration test drives the full salary-to-split flow with a fake payment adapter for transfer failure simulation and the real adapter for the happy path. This is the release gate.

---

## Out of Scope

- Web or mobile UI.
- PDF statements (CSV/JSON/HTML only; PDF only if time remains).
- MFA.
- Push and SMS notifications.
- International KYC adapter (the port exists; only Nigeria ships).
- Full admin UI.
- Multi-currency.
- Account deletion (documented follow-up; data export is in scope).
- Manual external Wallet funding.
- Direct external Wallet withdrawal.
- Weekly or fortnightly schedules.
- Investment, lending, or interest features.
- Advanced fraud scoring and machine-learning risk models.
- Reconciliation dashboard UI.

---

## Further Notes

### Delivery plan

- **Day 1:** repo scaffold, config, migrations, auth/users/sessions, Ledger, provider ports (Dojah/Paystack), Salary Account provisioning, webhook skeleton. Validate DVA creation and the admin pay-in path early.
- **Day 2:** Wallets, Beneficiaries, Rules, split engine, transfers, retries, reconciliation, notifications outbox, admin.
- **Day 3:** OpenAPI/Postman, tests, deploy, seed data, demo script, README/tool-choice writeup, bug fixes.

### Definition of done

The must-ship list works end to end against real sandboxes, with tests, a live URL, an OpenAPI spec, a Postman collection, a 3–5 minute demo, and the tool-choice writeup.

### Known risks and mitigations

1. **Paystack DVA test mode.** DVAs are documented as a registered-business feature in live mode; `test-bank` is the test path. Validate DVA creation on Day 1 and switch the collection adapter to Monnify if the test account cannot create one.
2. **Admin pay-in simulation.** Paystack documents DVA credit simulation through a demo-bank web app, not a documented API. Try the demo-bank adapter first; keep the test-only `simulate-credit` fallback documented and clearly labelled.
3. **Transfer failures.** Paystack test transfers always succeed, so failure/retry paths are tested with a fake adapter while the real adapter covers the happy path.
4. **Free-tier limits.** Neon and Render free tiers may cold-start or sleep. The demo should warm the service and use a seeded account.
5. **Three-day timebox.** The cut line is explicit. If a trade-off is needed, protect money correctness, idempotency, and the end-to-end flow before breadth.

### Assumptions

- The user is in Nigeria and verifies with BVN or NIN through Dojah.
- Paystack test mode can provision a DVA for the assessment account.
- Salary is credited to the Salary Account, not debited from an external bank account.
- Provider fees are absorbed by PaySplit in v1.
- The demo runs against sandbox credentials supplied through environment variables, never committed.

### Open decisions

None blocking. Any new decision that is hard to reverse should be recorded as an ADR and reflected here.
