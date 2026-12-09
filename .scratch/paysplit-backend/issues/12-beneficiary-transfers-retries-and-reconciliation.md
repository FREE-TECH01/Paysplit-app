# 12: Beneficiary Transfers, retries, and reconciliation

**What to build:** Beneficiary Allocations become Transfers through the `PaymentProvider` with a stable provider reference generated once and reused on every retry. Committed funds leave the Salary Account immediately and sit in `TRANSFERS_PAYABLE` until settlement. Signed transfer webhooks settle or reverse the Ledger entry. Only transient failures retry, with 1 minute, 5 minute, 15 minute, and 1 hour backoff up to five attempts; terminal failures need a manual retry after the User fixes details. A reconciliation job polls pending and uncertain Transfers and records mismatches.

**Blocked by:** 07 (Idempotent money endpoints), 11 (Automatic Split Execution)

**Status:** done
**Closed by:** ee5d18a (merged to main before the integration branch was cut; acceptance checkboxes not individually re-verified)

- [ ] A Beneficiary Allocation creates one Transfer with a unique provider reference.
- [ ] Initiation posts `SALARY_ACCOUNT:{user}` to `TRANSFERS_PAYABLE`; success posts `TRANSFERS_PAYABLE` to `PROVIDER_SETTLEMENT`; failure posts `TRANSFERS_PAYABLE` back to `SALARY_ACCOUNT:{user}`.
- [ ] `transfer.success`, `transfer.failed`, and `transfer.reversed` webhooks are signature-verified, deduplicated, and update the Transfer and Ledger.
- [ ] Retries reuse the same provider reference and never create a second payment.
- [ ] Only timeout, provider 5xx, and retryable provider reasons trigger automatic retry.
- [ ] Terminal failures stop retrying and surface an actionable reason.
- [ ] Uncertain Transfers are reconciled before any retry.
- [ ] Reconciliation mismatches create a reconciliation issue and an alert.
- [ ] Transfer state transitions follow pending to processing to success or failed, with retrying in between where applicable.
