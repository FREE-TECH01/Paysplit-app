# The ledger is double-entry, derived, and append-only

Every financial movement is a Journal Entry with balanced debits and credits across named Ledger Accounts. Balances are derived by summing Postings; there is no mutable balance column. Postings are insert-only, a deferred constraint trigger rejects an unbalanced entry at commit, and corrections are new reversal entries. We chose this over a balances table because money correctness and auditability outrank read performance at this volume, and the ledger can be rebuilt or reconciled from first principles.

## Consequences

- Salary Account and Wallet balances are SQL aggregates, not cached columns.
- A committed Beneficiary transfer is debited from the Salary Account immediately and held in `TRANSFERS_PAYABLE` until the provider settles it.
- Provider fees are platform-borne in v1 and recorded in `PROVIDER_FEE_EXPENSE`, so the user's allocation is exact.
