# 11: Automatic Split Execution

**What to build:** A confirmed Salary Payment triggers exactly one automatic Split Execution. Active rules are evaluated in deterministic priority order against the Salary Payment amount as the percentage base. Percentage amounts are floored to the kobo; fixed rules that cannot be fully funded are skipped rather than partially paid. Each Allocation snapshots the rule name, method, value, priority, and Destination. Wallet Allocations post the internal Ledger move and succeed; Beneficiary Allocations hand off to the transfer path. The execution reports successful, partially_completed, failed, or pending; an all-skipped run is failed with insufficient_funds; leftover kobo stays as Remaining Salary. If there are no active rules, no execution is created.

**Blocked by:** 06 (Salary Payment ingestion and ledger-backed balance), 10 (Split Rules)

**Status:** done
**Closed by:** 8c25441 (merged to main before the integration branch was cut; acceptance checkboxes not individually re-verified)

- [ ] One automatic Split Execution per Salary Payment, enforced by a unique constraint.
- [ ] No active rules means no Split Execution and the full amount remains Remaining Salary.
- [ ] Rules run in priority, creation-time, ID order and are deterministic for the same inputs.
- [ ] Percentage allocation is `floor(amount * bps / 10000)` with no floats.
- [ ] Fixed rules are skipped entirely when the remaining amount is insufficient.
- [ ] Zero-amount rules are skipped with `zero_amount`.
- [ ] Wallet Allocations post `SALARY_ACCOUNT:{user}` to `WALLET:{wallet}` and succeed.
- [ ] Beneficiary Allocations create the Transfer intent from `SALARY_ACCOUNT:{user}` to `TRANSFERS_PAYABLE`.
- [ ] The Salary Payment remaining amount is decremented atomically.
- [ ] An all-skipped execution is failed with `insufficient_funds`.
- [ ] A partially successful execution is `partially_completed`; an execution with in-flight Transfers is `pending`.
