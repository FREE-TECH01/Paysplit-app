# PaySplit Backend — Implementation Spec

**Parent PRD:** #1
**Status:** ready-for-agent
**Timebox:** 3 days
**Governed by:** `GLOSSARY.md` and ADRs `0001`–`0007`

---

## Problem Statement

A **User** who is paid monthly currently distributes that salary by hand: a transfer to a parent, a transfer to a sibling, a transfer into savings, and whatever remains for spending. Doing this manually every month is forgettable and error-prone, and it leaves no reliable record. The result is inconsistent saving, missed obligations, and poor visibility into where the salary went.

The backend must move money through third-party providers that fail, retry, and call back asynchronously. It must never pay a **Beneficiary** twice, never lose or invent a kobo, never create two **Split Executions** for the same **Salary Payment**, and always be able to explain every balance it reports. It must protect identity data, enforce authorization on every endpoint, and be usable by a separate web and mobile team that has only the API contract.

There is no UI in scope. The deliverable is a secure, documented, deployed API and the engine behind it.

## Solution

Build a Go HTTP API and worker that:

1. Registers and authenticates **Users** with email/password, short-lived access tokens, and rotating refresh sessions.
2. Verifies Nigerian **Users** through Dojah (BVN or NIN plus a selfie/liveness check) and gates every **Restricted Financial Action** on approval.
3. Provisions a Paystack test-mode **Salary Account** (DVA) for each verified **User**.
4. Lets **Users** manage **Wallets**, **Beneficiaries**, and **Split Rules** (fixed amount or percentage, with priority).
5. Receives salary into the **Salary Account** and creates exactly one automatic **Split Execution** per confirmed **Salary Payment**.
6. Supports **Run Now** against the oldest **Salary Payment** that still has unallocated funds.
7. Records every movement in an append-only, double-entry **Ledger** whose balances are derived, never mutated in place.
8. Sends **Beneficiary** transfers through Paystack idempotently, retries transient failures safely, reconciles against provider state, and never double-pays.
9. Exposes transaction history, balances, receipts, and CSV statements.
10. Raises in-app notifications and transactional email through a transactional outbox.
11. Gives **Admins** a separate login and a small surface for inspecting **Users** and initiating test **Salary Pay-ins**.
12. Ships an OpenAPI contract, Postman collection, tests, a live URL, and a README/tool-choice writeup.

The governing rule: **prefer a smaller, correct, well-built API over a large, broken one.**

---

## User Stories

### Account and authentication

1. As a new **User**, I want to register with my name, email, and password, so that I can start configuring my salary split.
2. As a new **User**, I want to receive a verification email, so that I can prove I own my email address.
3. As a new **User**, I want to resend the verification email if it expires or never arrives, so that I am not locked out of onboarding.
4. As a **User**, I want to log in with my email and password, so that I can access my account from the web or mobile client.
5. As a **User**, I want a short-lived access token and a rotating refresh token, so that a stolen access token has a limited window of usefulness.
6. As a **User**, I want my refresh token to rotate on every use, so that replay of an old refresh token is detected and the session is revoked.
7. As a **User**, I want to log out and revoke my current session, so that a shared or lost device cannot keep using my account.
8. As a **User**, I want to request a password reset by email, so that I can recover access if I forget my password.
9. As a **User**, I want password reset tokens to expire and be single-use, so that an old email cannot be used to take over my account.
10. As a **User**, I want to see and update my profile, so that my contact details stay current.
11. As a **User**, I want to change my password while authenticated, so that I can rotate a compromised credential.
12. As a **User**, I want a JSON export of my data, so that I can take my information with me.
13. As a **User**, I want new-login and security-sensitive changes to trigger an alert, so that I notice unauthorized access.
14. As a **User**, I want expired sessions and idempotency keys to be cleaned up, so that old credentials and replay records do not linger.

### KYC and eligibility

15. As an unverified **User**, I want to start **KYC** with either my BVN or my NIN, so that I can verify using the identifier I have.
16. As an unverified **User**, I want to submit a selfie with my identifier, so that identity and liveness are checked in one flow.
17. As an unverified **User**, I want to see my **Verification Status** and the reason for any failure, so that I know what to do next.
18. As an unverified **User**, I want a retryable failure to let me try again up to three times, so that a blurry photo or typo does not permanently block me.
19. As an unverified **User**, I want a terminal rejection to be clearly distinguished from a retryable failure, so that I do not waste attempts.
20. As an unverified **User**, I want to configure **Wallets**, **Beneficiaries**, and draft **Split Rules**, so that I can prepare before verification completes.
21. As an unverified **User**, I want activation, salary receipt, and disbursement blocked with a clear `kyc_required` error, so that I understand why money cannot move yet.
22. As a verified **User**, I want a **KYC Tier** that unlocks a **Salary Account** and disbursement within configured limits, so that I can use the product fully.
23. As a verified **User**, I want per-transaction and daily limits enforced, so that a compromised account cannot drain everything at once.
24. As a **User**, I want my BVN/NIN and selfie discarded after verification, so that my raw identity data is not retained by PaySplit.
25. As a **User**, I want only a masked identifier and a hash stored, so that even a database leak does not expose my full identity number.
26. As a **User**, I want asynchronous verification results delivered by webhook to update my status, so that pending checks resolve without me refreshing.

### Salary Account and Salary Payment

27. As a verified **User**, I want a dedicated **Salary Account** provisioned automatically, so that my employer can pay my salary into it.
28. As a verified **User**, I want to see the account number, account name, and bank name, so that I can share them with my employer.
29. As a verified **User**, I want to trigger provisioning again if it failed, so that a transient provider error does not leave me stuck.
30. As a verified **User**, I want to set my expected salary day, so that PaySplit can remind me before payday.
31. As a verified **User**, I want to see my **Salary Account** balance, so that I know how much **Remaining Salary** I have.
32. As a verified **User**, I want salary credits detected by a signed provider webhook, so that my split runs without manual intervention.
33. As a verified **User**, I want duplicate salary webhooks ignored, so that my salary is not credited twice.
34. As a verified **User**, I want a **Salary Payment** to record its amount, allocated amount, and remaining amount, so that the split always has a trustworthy base.
35. As a verified **User**, I want a **Pay Cycle** to be a reporting month only, so that a second salary in the same month does not confuse execution.

### Wallets, Beneficiaries, and Split Rules

36. As a **User**, I want to create a **Wallet** with a name, category, optional target, and description, so that I can earmark savings for a purpose.
37. As a **User**, I want to list and inspect my **Wallets**, so that I can see what I have set up.
38. As a **User**, I want to update a **Wallet**, so that I can rename it or change its target.
39. As a **User**, I want to delete a **Wallet** only when its balance is zero and no **Split Rule** uses it, so that funds and rules are never orphaned.
40. As a **User**, I want to perform a **Wallet Return** to move a **Wallet** balance back to my **Salary Account**, so that I can empty a **Wallet** before deleting it.
41. As a **User**, I want to add a **Beneficiary** with a bank, account number, category, and narration, so that I can pay someone repeatedly.
42. As a **User**, I want PaySplit to resolve and confirm the **Beneficiary** account name, so that I do not send money to the wrong person.
43. As a **User**, I want my **Beneficiary** account number stored encrypted and shown masked, so that my recipients' details are protected.
44. As a **User**, I want to list, inspect, update, and soft-delete **Beneficiaries**, so that I can maintain my recipient list.
45. As a **User**, I want **Beneficiary** deletion blocked while a **Split Rule** uses it, so that a split cannot fail because its **Destination** disappeared.
46. As a **User**, I want to create a **Split Rule** that sends a fixed amount to a **Wallet** or **Beneficiary**, so that a known obligation is paid exactly.
47. As a **User**, I want to create a **Split Rule** that sends a percentage of my **Salary Payment**, so that my allocation scales with my salary.
48. As a **User**, I want to give **Split Rules** a priority, so that the order of allocation is deterministic when funds are tight.
49. As a **User**, I want only one non-deleted **Split Rule** per **Destination**, so that the **Destination**'s allocation is unambiguous.
50. As a **User**, I want to activate, pause, resume, and delete **Split Rules**, so that I can control when they apply.
51. As a **User**, I want activation rejected if active percentage **Split Rules** exceed 100%, so that I cannot configure an impossible split.
52. As a **User**, I want fixed **Split Rules** allowed alongside a 100% percentage set, with a warning that they may be skipped, so that I can express conditional obligations.
53. As a **User**, I want the API to reject invalid combinations (fixed and percentage together, wrong **Destination** fields), so that bad rules never reach execution.

### Automatic and manual execution

54. As a **User**, I want a confirmed **Salary Payment** to trigger exactly one automatic **Split Execution**, so that my split runs reliably once per salary.
55. As a **User**, I want no **Split Execution** created when I have no active **Split Rules**, so that my salary simply remains unallocated.
56. As a **User**, I want **Split Rules** evaluated in deterministic priority order, so that the same inputs always produce the same result.
57. As a **User**, I want percentage amounts floored to the kobo, so that rounding never creates money.
58. As a **User**, I want fixed **Split Rules** that cannot be fully funded to be skipped rather than partially paid, so that obligations are all-or-nothing.
59. As a **User**, I want any leftover kobo to stay in my **Salary Account**, so that nothing is lost.
60. As a **User**, I want a **Split Execution** to report `successful`, `partially_completed`, `failed`, or `pending`, so that I know the outcome at a glance.
61. As a **User**, I want an all-skipped **Split Execution** to be `failed` with `insufficient_funds`, so that a no-op is not reported as success.
62. As a **User**, I want to trigger **Run Now**, so that I can allocate **Remaining Salary** without waiting for the next pay cycle.
63. As a **User**, I want **Run Now** to use the oldest **Salary Payment** with remaining funds, so that percentage **Split Rules** have an unambiguous base.
64. As a **User**, I want **Run Now** to skip **Split Rules** already satisfied for that **Salary Payment**, so that I do not double-allocate.
65. As a **User**, I want **Run Now** to retry skipped or failed **Split Rules** if funds are now available, so that a temporary shortfall can be corrected.
66. As a **User**, I want **Run Now** to return `409 no_available_funds` when nothing is left, so that the client can show a clear empty state.
67. As a **User**, I want concurrent **Run Now** requests to be safe, so that two taps cannot double-disburse.
68. As a **User**, I want a **Split Execution** to snapshot the rule name, method, value, priority, and **Destination**, so that history is stable after a rule changes.

### Ledger, transfers, and reconciliation

69. As a **User**, I want every financial movement recorded as a balanced **Journal Entry**, so that the books always reconcile.
70. As a **User**, I want balances derived from **Postings**, so that reported balances can always be traced to immutable entries.
71. As a **User**, I want a committed **Beneficiary** transfer to leave my **Salary Account** immediately, so that available salary reflects money already committed.
72. As a **User**, I want a failed **Transfer** to return the committed amount to my **Salary Account**, so that a provider failure does not lose my money.
73. As a **User**, I want provider fees absorbed by PaySplit in v1, so that my allocation is exactly what I configured.
74. As a **User**, I want **Transfers** retried only for transient failures, so that a bad account number is not retried forever.
75. As a **User**, I want retries to reuse the same idempotency reference, so that a retry can never pay twice.
76. As a **User**, I want terminal failures surfaced with an actionable reason, so that I can fix the **Beneficiary** and retry manually.
77. As a **User**, I want pending and uncertain **Transfers** reconciled against Paystack, so that a missed webhook does not leave money in limbo.
78. As a **User**, I want **Reconciliation** mismatches recorded and alerted, so that an operator can investigate.
79. As a **User**, I want duplicate webhook deliveries ignored by event ID, so that callbacks are safe to replay.
80. As a **User**, I want **Transfers** to survive provider delays and restarts, so that a crash does not lose an in-flight disbursement.

### History, receipts, and statements

81. As a **User**, I want paginated, filterable transaction history, so that I can find a specific movement.
82. As a **User**, I want transaction detail with source, **Destination**, amount, currency, status, and provider reference, so that I can understand any movement.
83. As a **User**, I want a receipt for a disbursement, so that I have a record I can share.
84. As a **User**, I want a CSV statement for a date range with opening and closing balances, so that I can reconcile my account.
85. As a **User**, I want the statement period capped at twelve months, so that exports stay fast and bounded.
86. As a **User**, I want an HTML receipt view, so that I can read a receipt without downloading a file.
87. As a **User**, I want a JSON receipt, so that a client can render or store it.

### Notifications

88. As a **User**, I want a welcome and email-verification message, so that I can complete onboarding.
89. As a **User**, I want a verification-result email, so that I know whether I passed **KYC**.
90. As a **User**, I want a salary-received notification, so that I know my split is starting.
91. As a **User**, I want a receipt per disbursement, so that every payment is documented.
92. As a **User**, I want a failed-**Transfer** alert, so that I can act quickly.
93. As a **User**, I want a split completed, partial, or failed notification, so that I know the outcome.
94. As a **User**, I want an insufficient-funds notification, so that I understand why a **Split Rule** was skipped.
95. As a **User**, I want an upcoming-split reminder, so that I can adjust **Split Rules** before payday.
96. As a **User**, I want a monthly split summary, so that I can review the month.
97. As a **User**, I want to mute optional alerts while still receiving mandatory security and compliance notices, so that I stay informed without noise.
98. As a **User**, I want notifications deduplicated per event, recipient, and channel, so that retries do not spam me.

### Admin and operations

99. As an **Admin**, I want a separate login that issues an admin-scoped token, so that customer and admin access are not mixed.
100. As an **Admin**, I want to list and search **Users** and inspect a **User**'s detail, so that I can support them.
101. As an **Admin**, I want to view platform salary transactions, so that I can investigate a split.
102. As an **Admin**, I want to initiate a test **Salary Pay-in** to a **User**'s **Salary Account**, so that I can demonstrate the end-to-end flow.
103. As an **Admin**, I want to list and inspect **Salary Pay-ins**, so that I can track confirmation.
104. As an **Admin**, I want to update my profile and password, so that I can maintain my own account.
105. As an operator, I want health and readiness endpoints, so that the platform can monitor the service.
106. As an operator, I want an authenticated internal tick endpoint, so that an external cron can wake the job worker.
107. As an operator, I want structured logs, request IDs, and audit records, so that incidents can be traced.
108. As an API consumer, I want an OpenAPI spec, Swagger UI, Postman collection, and curl examples, so that I can integrate without asking questions.
109. As an API consumer, I want consistent errors, pagination, money representation, and idempotency semantics, so that client code is predictable.
110. As an API consumer, I want stable status enums and timestamps, so that I can render state reliably.

---

## Implementation Decisions

### 1. Architecture and module boundaries

- **Modular monolith** in Go, deployed as one service running both the HTTP API and a background worker.
- **Chi** for routing, **pgx** for PostgreSQL, **sqlc** for typed SQL, **golang-migrate** for migrations, **OpenAPI** as the contract (ADR 0001).
- Provider access is behind two ports (ADR 0004):
  - `VerificationProvider`: identity verification, webhook parsing.
  - `PaymentProvider`: **Salary Account** provisioning, bank list, account resolution, **Transfer** initiation, **Transfer** lookup, webhook verification.
- The **Ledger**, **Split Engine**, and scheduler never import a provider adapter. A region router selects the **KYC** adapter from the **User**'s country; v1 ships only Nigeria/Dojah.
- Background work uses a PostgreSQL job table with `FOR UPDATE SKIP LOCKED`, advisory-lock scheduler leadership, and an external cron ping. No Redis (ADR 0005).
- Dependency direction: HTTP API → application services → store, **Ledger**, provider ports. Adapters depend on ports, never the reverse.

Modules:

- **Config** — environment parsing and production safety checks.
- **Domain** — money, statuses, entities, errors, glossary vocabulary.
- **Store** — typed SQL queries and transactions.
- **Ledger** — chart of accounts, balanced posting, derived balances.
- **Split Engine** — rule validation, deterministic allocation, execution state.
- **Transfers** — provider calls, state machine, retries, **Reconciliation**.
- **Auth** — registration, login, tokens, sessions, password reset, email verification.
- **KYC** — provider adapter, **Verification Status** mapping, retention rules.
- **Salary** — **Salary Account** provisioning, **Salary Payment** ingestion, balances.
- **Wallets / Beneficiaries / Split Rules** — CRUD, guards, lookup.
- **Notifications** — outbox, templates, preferences, dispatch.
- **Admin** — admin auth and inspection/**Salary Pay-in** surface.
- **Jobs** — queue, scheduler, workers.
- **HTTP API** — routing, middleware, validation, error mapping, OpenAPI.

### 2. Domain vocabulary and statuses

The spec uses the canonical terms from `GLOSSARY.md`. Non-canonical terms such as "collection account", "virtual account", "payout", and "pay-in" (except **Salary Pay-in**) do not appear in API responses or code identifiers.

Statuses:

- **Split Rule Status**: `draft`, `active`, `paused`, `deleted`.
- **Split Execution Status**: `pending`, `successful`, `partially_completed`, `failed`.
- **Allocation Status**: `pending`, `success`, `skipped`, `failed`, `retrying`.
- **Transfer Status**: `pending`, `processing`, `success`, `failed`, `retrying`.
- **Verification Status**: `not_started`, `in_progress`, `pending_review`, `action_required`, `approved`, `rejected`, `re_verification_required`.
- **KYC Tier**: `unverified`, `verified`.
- **Salary Account Status**: `pending`, `active`, `failed`, `disabled`.
- **Salary Pay-in Status**: `pending`, `confirmed`, `failed`.

### 3. Money

- NGN only in v1. Every amount is an integer number of kobo in a `BIGINT`; currency is explicit on every record and response (ADR 0002).
- No floating-point money anywhere, including tests and CSV output.
- Percentages are stored as basis points. Allocation is `floor(amount * bps / 10000)`.
- The percentage base is the **Salary Payment** amount, not the remaining amount.
- Leftover kobo stays in the **Salary Account**.
- Fixed **Split Rules** are all-or-nothing: if the full amount is unavailable, the **Allocation** is skipped.
- Provider fees are platform-borne in v1 and recorded in `PROVIDER_FEE_EXPENSE`, so the **User**'s allocation is exact.

### 4. Authentication and sessions

- Passwords hashed with Argon2id.
- 15-minute access JWT, 30-day refresh token.
- Refresh tokens are random, stored only as a hash in a `Session` row, and rotated on every use.
- Reuse of a rotated refresh token revokes the session and raises a security alert.
- Email verification and password reset use single-use, expiring, hashed tokens.
- All protected routes require a bearer token; all repository queries are scoped by `user_id`.
- Admin routes require an admin-scoped token from a separate admin login; there is no admin self-signup.
- Rate limits apply to registration, login, refresh, password reset, verification, **Run Now**, and **Transfer** endpoints.

### 5. KYC

- Provider: Dojah sandbox.
- Combined identity + liveness via `POST /api/v1/kyc/{bvn|nin}/verify` with the identifier and a base64 selfie.
- Approval requires identity found and a selfie match at or above the configured threshold (default 90).
- Mapping:
  - `approved`: identity found and selfie match at or above threshold.
  - `action_required`: retryable failure (low match, blurry image, malformed identifier); up to 3 attempts.
  - `rejected`: terminal mismatch or fraud after retries.
  - `pending_review`: provider returns pending/ongoing.
  - `provider_unavailable`: timeout or 5xx; retry later.
- Store only the masked identifier, a SHA-256 hash, the provider reference, and the result. Discard the raw identifier and selfie after the provider call.
- A Dojah webhook updates pending results; events are deduplicated by provider reference.
- **KYC Tiers**:
  - `unverified`: configure **Wallets**, **Beneficiaries**, and draft **Split Rules**; limit 0; no **Salary Account**, activation, or disbursement.
  - `verified`: **Salary Account**, activation, and disbursement within limits.
- Default verified limits: NGN 500,000 per transaction and NGN 2,000,000 per day, configurable.

### 6. Salary Account and Salary Payment

- Paystack test-mode DVA, `preferred_bank: "test-bank"`.
- **Salary Account** statuses: `pending`, `active`, `failed`, `disabled`.
- Provisioning is retried by a job; a failed account can be re-provisioned.
- **Salary Payments** are created only from a signed `charge.success` webhook or a confirmed **Salary Pay-in**.
- The **Salary Payment** provider reference is the idempotency unit. A unique constraint on provider + provider reference prevents duplicates (ADR 0003).
- One automatic **Split Execution** per **Salary Payment**, enforced by a unique constraint.
- A **Pay Cycle** is the calendar month used only for display and reporting; it never triggers execution.
- **Salary Payment** tracks `amount_minor`, `allocated_minor`, and `remaining_minor`, with a database check that they reconcile.

### 7. Wallets, Beneficiaries, and Split Rules

**Wallets**

- Fields: name, category, optional target, description, status (`active`/`deleted`).
- Unique active name per **User**.
- Soft-delete only.
- Deletion is blocked when the **Wallet** balance is greater than zero or a non-deleted **Split Rule** targets it.
- **Wallet Return** moves the full or partial **Wallet** balance to the **Salary Account** as an internal **Ledger** move.

**Beneficiaries**

- Fields: name, category, bank code, bank name, encrypted account number, masked account number, resolved account name, narration, status (`active`/`deleted`).
- On create and update, call Paystack `/bank/resolve` with account number and bank code; require success.
- Store the full account number encrypted with AES-256-GCM; return only the masked value.
- Cache the Paystack bank list; validate bank codes.
- Soft-delete only.
- Deletion is blocked while a non-deleted **Split Rule** targets the **Beneficiary**.
- Historical transactions and **Allocation** snapshots remain after deletion.

**Split Rules**

- A **Split Rule** targets exactly one **Destination**: a **Wallet** or a **Beneficiary**.
- A **Split Rule** uses exactly one method: `fixed` (amount in kobo) or `percentage` (basis points).
- Priority is 1–10; ordering is priority ascending, then creation time, then ID.
- Lifecycle: `draft` → `active` ⇄ `paused` → `deleted`.
- At most one non-deleted **Split Rule** per **Destination**.
- Activation rejects a set whose active percentage **Split Rules** sum above 100% with `422 over_allocated`.
- Fixed **Split Rules** do not count toward the percentage cap; they are evaluated at execution and skipped if unfunded.
- A 100% percentage set plus a fixed **Split Rule** is allowed, with a warning that the fixed rule may be skipped.
- A **Split Rule** may not be activated if the **User** is unverified.

### 8. Split Engine

Automatic execution is triggered by the confirmed **Salary Payment** webhook. If there are no active **Split Rules**, no **Split Execution** is created and the full amount remains **Remaining Salary**.

Algorithm:

1. Load active **Split Rules** for the **User**, ordered by priority, creation time, and ID.
2. Create the **Split Execution** with the **Salary Payment** amount as the base.
3. For each **Split Rule**:
   - Compute the requested amount: fixed amount, or `floor(salary amount * bps / 10000)` for percentage.
   - If the requested amount is zero, skip with `zero_amount`.
   - If the requested amount exceeds the **Salary Payment**'s remaining amount, skip with `insufficient_funds`.
   - Otherwise, snapshot the rule and create the **Allocation**.
   - For a **Wallet** **Destination**, post the internal **Ledger** move from the **Salary Account** to the **Wallet** and mark the **Allocation** successful.
   - For a **Beneficiary** **Destination**, post the **Transfer** initiation from the **Salary Account** to `TRANSFERS_PAYABLE`, create the **Transfer** as pending, and hand it to the provider.
   - Decrement the **Salary Payment**'s remaining amount atomically.
4. Determine the **Split Execution Status**:
   - `successful`: every applicable active **Split Rule** succeeded.
   - `partially_completed`: at least one succeeded and at least one was skipped or failed.
   - `failed`: nothing succeeded and at least one was skipped or failed; an all-skipped run is `failed` with `insufficient_funds`.
   - `pending`: at least one **Transfer** is in flight or retrying; finalize when all settle.

**Run Now**:

- Select the oldest **Salary Payment** with `remaining_minor > 0`.
- Exclude **Split Rules** that already have a successful or pending **Allocation** for that **Salary Payment**.
- Allow retry of **Split Rules** that were skipped or failed if funds are now available.
- Create a separate manual **Split Execution**.
- No funds returns `409 no_available_funds`.
- Concurrency is controlled so simultaneous webhook delivery or **Run Now** calls cannot double-allocate; use a row lock on the **Salary Payment** and unique constraints as the backstop.

### 9. Ledger

The **Ledger** is the only source of truth. Balances are derived by summing **Postings**; there is no mutable balance column (ADR 0006).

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

- `ledger_postings` is insert-only. A deferred constraint trigger rejects any **Journal Entry** whose debits and credits differ at commit.
- A unique business reference makes posting idempotent; corrections are new reversal **Journal Entries**, never edits.
- A committed **Beneficiary** **Transfer** is debited from the **Salary Account** immediately and held in `TRANSFERS_PAYABLE` until settled.
- A failed **Transfer** reverses `TRANSFERS_PAYABLE` back to the **Salary Account**.
- Provider fees are platform-borne in v1.
- Reference conventions are stable and derived from the business event: salary receipt, wallet allocation, transfer initiation, transfer settlement, transfer reversal, **Wallet Return**, and provider fee. Each reference includes the business identifier that makes replay detectable.

### 10. Transfers, retries, and Reconciliation

**Transfer** state machine:

- `pending` → `processing` → `success`
- `pending` → `processing` → `failed`
- `pending` → `processing` → `retrying` → `processing` → `success`/`failed`
- Terminal failures do not auto-retry.

Rules:

- Every **Transfer** has a stable provider reference generated once and reused on every retry.
- Automatic retries only for transient failures: timeout, provider 5xx, and retryable provider reasons.
- Backoff: 1 minute, 5 minutes, 15 minutes, 1 hour; maximum 5 attempts.
- Terminal failures (invalid account, duplicate, provider balance) require a manual retry after the **User** fixes details.
- A **Reconciliation** job polls pending and uncertain **Transfers** every 5 minutes and DVA credits every 15 minutes.
- Mismatches create a `reconciliation_issues` row and an alert.
- Paystack test **Transfers** always succeed, so the failure state machine is tested with a fake adapter; the real adapter covers the happy path.
- Webhooks verify the Paystack HMAC, deduplicate event IDs, and reject replays.
- A **Transfer** that is uncertain after a provider timeout is reconciled before any retry, to avoid double payment.

### 11. Idempotency

- `Idempotency-Key` is required on **Run Now**, **Salary Pay-in**, **Transfer** retry, and **Wallet Return**.
- Keys are stored with **User**, route, request hash, and response for 24 hours.
- Same key with a different body returns `409 idempotency_conflict`.
- Same key with the same body replays the stored response with `Idempotent-Replayed: true`.
- The database enforces uniqueness on key and **User**.
- Expired keys are removed by a daily job.

### 12. Webhooks

- `POST /webhooks/paystack` verifies the HMAC signature, deduplicates by event ID, stores the raw event, and processes it transactionally.
- `POST /webhooks/dojah` verifies the provider signature, deduplicates by provider reference, and updates the **Verification Status**.
- Salary: `charge.success` creates the **Salary Payment** and triggers automatic execution.
- **Transfers**: `transfer.success`, `transfer.failed`, and `transfer.reversed` update the **Transfer** and post the matching **Journal Entry**.
- Webhook handlers return 2xx quickly and enqueue slow work.
- Replayed or unknown events are acknowledged without side effects.

### 13. Notifications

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
| Failed **Transfer** | yes | yes | mandatory |
| Split completed / partial / failed | no | yes | optional |
| Insufficient funds | no | yes | optional |
| Upcoming split reminder | no | yes | optional |
| Monthly split summary | yes | yes | optional |
| New login / security alert | no | yes | mandatory |

### 14. Admin

- One `admin` role, seeded via migration or environment variables; no self-signup.
- Separate `/admin/auth/login` issues an admin-scoped token.
- Admin endpoints: list/search **Users**, **User** detail, platform salary transactions, create **Salary Pay-in**, list/detail **Salary Pay-ins**, own profile/password.
- **Salary Pay-in** creates an intent, attempts the test demo-bank adapter or returns a prefilled demo-bank link, and relies on the real `charge.success` webhook to create the **Salary Payment** and trigger the split.
- If demo-bank automation is unreliable, a documented test-only `POST /admin/pay-ins/{id}/simulate-credit` emits a signed event through the same webhook handler, clearly labelled `test_mode`.

### 15. Jobs and scheduler

Automatic execution stays webhook-driven. The scheduler handles reminders, retries, **Reconciliation**, and summaries.

- Retry due **Transfers**: every 1 minute.
- Reconcile pending **Transfers**: every 5 minutes.
- Reconcile DVA credits: every 15 minutes.
- Expected-salary reminder: daily at 08:00 Africa/Lagos.
- Monthly split summary: 1st of the month.
- Retry pending **Salary Account** provisioning: hourly.
- Expire idempotency keys and sessions: daily.
- Send outbox notifications: continuous.
- Reconcile **Ledger** against provider: daily.

Job execution uses `FOR UPDATE SKIP LOCKED`, bounded attempts, exponential backoff, and a dead-letter state. Scheduler leadership uses a PostgreSQL advisory lock. An authenticated `POST /internal/tick` is idempotent and safe to call from an external cron.

### 16. API contract

- Base path `/api/v1`.
- Bearer auth; JSON request and response bodies.
- Money is an explicit `amount_minor` integer plus `currency` (`"NGN"`); no floats.
- Cursor pagination for transaction and activity lists.
- All timestamps RFC 3339 UTC.
- OpenAPI-first: the committed spec is the source for Chi server types and strict validation; Swagger UI is served at `/docs`; the Postman collection is generated from the spec.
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

Endpoint surface:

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

### 17. Security, PII, and audit

- Encrypt BVN/NIN and **Beneficiary** account numbers at rest with AES-256-GCM; store masked display values.
- Never log raw identifiers, selfies, account numbers, secrets, or tokens.
- Scope every repository query by `user_id`; admin routes use a separate role check.
- `audit_logs` records actor, action, resource, redacted diff, IP, user agent, and request ID for logins, **Split Rule** changes, disbursements, verification results, and admin actions.
- Rate-limit auth, password reset, verification, **Run Now**, and **Transfer** endpoints.
- Verify Paystack and Dojah webhook signatures; deduplicate and reject replayed events.
- Include a JSON user data export endpoint. Account deletion is deferred and documented.

### 18. Deployment, configuration, and observability

- Neon PostgreSQL and Render for the API + worker, one service.
- Free tiers only; no paid dependency.
- Migrations run on deploy or via an explicit command.
- Configuration comes from environment variables; secrets are never committed.
- Production refuses to start with development secrets.
- GitHub Actions runs unit and Postgres integration tests against a Postgres service container.
- Structured JSON logs with request IDs; health and readiness endpoints; Sentry optional.
- The demo warms the free-tier service before the walkthrough.

### 19. Data model

Core tables and constraints:

- `users` — unique lowercased email; role; **KYC** status and tier.
- `sessions` — hashed refresh token, expiry, revocation, reuse detection.
- `email_verification_tokens`, `password_reset_tokens` — hashed, expiring, single-use.
- `kyc_verifications` — masked identifier, hash, provider reference, status, attempt number.
- `salary_accounts` — one per **User**, provider reference, account details, status, expected salary day.
- `salary_payments` — unique provider reference; amount, allocated, remaining with a reconciliation check.
- `wallets` — soft-delete, unique active name per **User**.
- `beneficiaries` — encrypted account number, masked value, resolved name, soft-delete.
- `split_rules` — exactly one **Destination**, exactly one method, priority, status; one non-deleted rule per **Destination**.
- `split_executions` — one automatic execution per **Salary Payment**; status; amount snapshots.
- `split_allocations` — unique per execution and rule; rule snapshot; requested and allocated amounts; status and reason.
- `transfers` — unique provider reference; one per **Allocation**; status, attempts, next retry.
- `wallet_returns` — idempotency key, amount, status.
- `ledger_accounts`, `ledger_transactions`, `ledger_postings` — append-only; balanced at commit.
- `notifications`, `notification_preferences` — outbox and in-app records; dedupe by event key, **User**, and channel.
- `audit_logs` — actor, action, resource, redacted diff, request metadata.
- `idempotency_keys` — key + **User** unique; request hash; stored response; expiry.
- `jobs` — status, run time, attempts, lock metadata.
- `salary_payins` — **Admin**, **User**, **Salary Account**, amount, status, provider reference.
- `webhook_events` — unique provider + event ID; raw payload; processed timestamp.
- `reconciliation_issues` — type, reference, details, open/resolved.

### 20. Delivery plan

- **Day 1:** repository scaffold, config, migrations, auth/users/sessions, **Ledger**, provider ports (Dojah/Paystack), **Salary Account** provisioning, webhook skeleton. Validate DVA creation and the **Salary Pay-in** path early.
- **Day 2:** **Wallets**, **Beneficiaries**, **Split Rules**, **Split Engine**, **Transfers**, retries, **Reconciliation**, notifications outbox, admin.
- **Day 3:** OpenAPI/Postman, tests, deploy, seed data, demo script, README/tool-choice writeup, bug fixes.

---

## Testing Decisions

### The seam

**One primary seam: the HTTP API against real PostgreSQL.**

```
tests → HTTP API (routing, auth, validation, handlers, error envelope)
             ↓
     application services (Split Engine, Ledger, Transfers, KYC, Jobs)
             ↓
     real PostgreSQL          PaymentProvider / VerificationProvider ports
                                      ↓
                        real sandbox adapters (small smoke suite)
                        deterministic fakes (main suite)
```

- Tests start the real router and handlers, send HTTP requests, and assert status, error code, response body, and subsequent API state.
- PostgreSQL is real, not mocked, in CI and locally.
- The provider ports from ADR 0004 are the only substitution point. Fakes are selected at process startup, so failure, retry, and webhook paths are deterministic without adding an internal seam.
- Tests do not call application services, stores, or **Ledger** functions directly. The exception is pure money arithmetic, where an HTTP test cannot express rounding boundaries cleanly.
- The real Dojah and Paystack sandbox calls live in a small opt-in smoke suite, separate from the deterministic main suite.

### What makes a good test

- Asserts external behaviour: HTTP status, stable error code, response shape, persisted state visible through the API, **Ledger** balances, and provider call counts.
- Does not assert private function names, internal query shapes, or implementation details.
- Is deterministic: fixed clock where time matters, explicit test data, no reliance on provider latency.
- Is isolated: each test gets a clean database state or a unique tenant; no order dependence.
- Exercises the real database constraints, not just application validation.
- Uses the glossary vocabulary in test names and fixtures.

### Test suites

**Unit tests (pure functions only)**

- Money: percentage floor, basis-point boundaries, no float drift, zero and negative guards.
- Status transitions that are pure functions.

**HTTP integration tests (the main suite)**

- Auth: register → verify email → login → refresh rotation → reuse detection → logout; password reset single use.
- KYC: start → verify approved; retryable failure → retry limit; terminal rejection; pending webhook; unverified blocked from **Restricted Financial Actions**.
- **Salary Account**: provision → active; provisioning retry; balance derived from the **Ledger**.
- **Wallets**: CRUD; soft-delete guards; **Wallet Return** empties the **Wallet** and allows deletion.
- **Beneficiaries**: lookup required; encrypted at rest, masked in responses; deletion blocked while a **Split Rule** exists.
- **Split Rules**: fixed and percentage; one per **Destination**; lifecycle; over-allocation rejected; fixed rule allowed beside 100% with warning.
- **Split Engine**: priority order; percentage base; floor; fixed skip; all-skipped `failed`; partial success; no active rules → no execution; **Remaining Salary** retained.
- **Run Now**: oldest **Salary Payment**; excludes satisfied rules; retries skipped/failed; `409 no_available_funds`; concurrent calls do not double-allocate.
- **Ledger**: balanced entry accepted; unbalanced rejected at commit; idempotent reference; derived balances; reversal.
- **Transfers**: success and failure; `TRANSFERS_PAYABLE` clears; failed **Transfer** returns funds; same reference across retries; terminal failure requires manual retry.
- **Webhooks**: valid signature accepted; invalid rejected; duplicate event ID ignored; salary webhook creates one **Salary Payment** and one automatic execution.
- **Idempotency**: same key/same body replays; same key/different body conflicts; 24-hour expiry.
- **History and statements**: cursor pagination; receipt; CSV opening/closing balances match the **Ledger**.
- **Notifications**: outbox written in the same transaction; dedupe per event/recipient/channel; mandatory notices ignore preferences.
- **Admin**: separate login; user token rejected on admin routes; **Salary Pay-in** confirmation triggers the split.
- **Ops**: health, readiness, authenticated tick, job retry.

**Concurrency tests**

- Duplicate salary webhooks delivered simultaneously → one **Salary Payment**, one automatic **Split Execution**.
- Simultaneous **Run Now** → no double allocation.
- Simultaneous **Transfer** retry → one provider call for the idempotency reference.
- Crash between **Transfer** initiation and provider response → **Reconciliation** resolves without double payment.

**Sandbox smoke suite (opt-in)**

- Dojah verification with the documented test identifiers.
- Paystack **Salary Account** provisioning with `test-bank`.
- Paystack bank resolution and a happy-path **Transfer**.
- Webhook signature verification against a real payload shape.
- Runs only when sandbox credentials are present; never blocks the deterministic suite.

### Prior art

This is a greenfield repository, so there is no existing test suite to mirror. The closest prior art is the standard Go table-driven test style with `httptest`, a real Postgres test database, and fake adapters behind interfaces. The **Split Engine**, **Ledger**, and **Transfer** state machine are the highest-risk modules and deserve the densest HTTP-level coverage.

---

## Out of Scope

- Web or mobile UI.
- PDF statements (CSV/JSON/HTML only; PDF only if time remains).
- MFA.
- Push and SMS notifications.
- International **KYC** adapter (the port exists; only Nigeria ships).
- Full admin UI.
- Multi-currency.
- Account deletion (documented follow-up; data export is in scope).
- Manual external **Wallet** funding.
- Direct external **Wallet** withdrawal.
- Weekly or fortnightly schedules.
- Investment, lending, or interest features.
- Advanced fraud scoring and machine-learning risk models.
- **Reconciliation** dashboard UI.

---

## Further Notes

### Known risks and mitigations

1. **Paystack DVA test mode.** DVAs are documented as a registered-business feature in live mode; `test-bank` is the test path. Validate DVA creation on Day 1 and switch the collection adapter to Monnify if the test account cannot create one.
2. **Salary Pay-in simulation.** Paystack documents DVA credit simulation through a demo-bank web app, not a documented API. Try the demo-bank adapter first; keep the test-only `simulate-credit` fallback documented and clearly labelled.
3. **Transfer failures.** Paystack test transfers always succeed, so failure/retry paths are tested with a fake adapter while the real adapter covers the happy path.
4. **Free-tier limits.** Neon and Render free tiers may cold-start or sleep. The demo should warm the service and use a seeded account.
5. **Three-day timebox.** The cut line is explicit. If a trade-off is needed, protect money correctness, idempotency, and the end-to-end flow before breadth.

### Assumptions

- The **User** is in Nigeria and verifies with BVN or NIN through Dojah.
- Paystack test mode can provision a DVA for the assessment account.
- Salary is credited to the **Salary Account**, not debited from an external bank account.
- Provider fees are absorbed by PaySplit in v1.
- The demo runs against sandbox credentials supplied through environment variables, never committed.

### Definition of done

The must-ship list works end to end against real sandboxes, with tests, a live URL, an OpenAPI spec, a Postman collection, a 3–5 minute demo, and the tool-choice writeup.

### Open decisions

None blocking. Any new decision that is hard to reverse should be recorded as an ADR and reflected in this spec.
