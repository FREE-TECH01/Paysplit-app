# 25: Run Now database-level double-allocation backstop

**What to build:** Concurrent manual Run Now calls cannot double-fund a rule even if the advisory lock fails. A database constraint backs the application-level exclusion of rules that already have a successful or pending Allocation for a given Salary Payment.

**Blocked by:** 13 (Run Now)

**Status:** done
**Closed by:** ba4ff66, merged to integration/spec-paysplit-backend as 5b4708d

- [x] A unique constraint or trigger prevents two non-deleted executions funding the same (rule, salary_payment) pair when either allocation is successful or pending.
- [x] A concurrency test demonstrates one success and one rejection when the advisory lock is bypassed or two payments are targeted simultaneously.
- [x] Existing Run Now behaviour and idempotency semantics are unchanged.
