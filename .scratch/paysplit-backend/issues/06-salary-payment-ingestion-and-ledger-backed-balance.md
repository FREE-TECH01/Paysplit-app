# 06: Salary Payment ingestion and ledger-backed balance

**What to build:** A signed Paystack `charge.success` webhook creates exactly one Salary Payment for the Salary Account, posts the salary-receipt Journal Entry, and makes the amount visible as the Salary Account balance derived from Ledger Postings. Duplicate webhook deliveries are acknowledged without creating a second payment. The Pay Cycle is recorded as a display month only.

**Blocked by:** 05 (Salary Account provisioning)

**Status:** done
**Closed by:** c9d8c19 (merged to main before the integration branch was cut; acceptance checkboxes not individually re-verified)

- [ ] The Paystack webhook verifies the HMAC signature and rejects invalid signatures.
- [ ] Webhook events are deduplicated by provider event ID.
- [ ] A valid salary credit creates one Salary Payment keyed by provider and provider reference; duplicates create none.
- [ ] The salary receipt posts a balanced Journal Entry: debit `PROVIDER_SETTLEMENT`, credit `SALARY_ACCOUNT:{user}`.
- [ ] The Salary Payment stores amount, allocated, and remaining, with a database check that they reconcile.
- [ ] The Salary Account balance is derived from Postings, not a mutable balance column.
- [ ] The Pay Cycle is recorded for reporting and does not trigger execution.
- [ ] Unbalanced Journal Entries are rejected at commit.
