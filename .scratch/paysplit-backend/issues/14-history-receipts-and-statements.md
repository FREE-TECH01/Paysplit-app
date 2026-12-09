# 14: History, receipts, and statements

**What to build:** A User browses paginated, filterable transaction history, opens a transaction detail with source, Destination, amount, currency, status, and provider reference, downloads or views a receipt as HTML or JSON, and exports a CSV statement for a date range with opening and closing balances. Statement periods are capped at twelve months.

**Blocked by:** 12 (Beneficiary Transfers, retries, and reconciliation)

**Status:** done
**Closed by:** 6da709e (merged to main before the integration branch was cut; acceptance checkboxes not individually re-verified)

- [ ] `GET /transactions` supports cursor pagination and filters and returns only the User's movements.
- [ ] `GET /transactions/{id}` returns source, Destination, `amount_minor`, currency, status, and provider reference.
- [ ] `GET /transactions/{id}/receipt` returns HTML or JSON as requested.
- [ ] `GET /statements` returns CSV with an opening balance, movements, and a closing balance that reconcile to the Ledger.
- [ ] A date range longer than twelve months returns `validation_error`.
- [ ] Money in CSV is integer kobo with an explicit currency, never a float.
