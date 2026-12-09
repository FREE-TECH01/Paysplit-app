# 13: Run Now

**What to build:** A User triggers a manual Split Execution against the oldest Salary Payment with remaining funds. The run excludes rules that already have a successful or pending Allocation for that payment, may retry skipped or failed rules if funds are now available, and creates a separate manual execution. No available funds returns `409 no_available_funds`. Concurrent Run Now calls cannot double-allocate.

**Blocked by:** 07 (Idempotent money endpoints), 12 (Beneficiary Transfers, retries, and reconciliation)

**Status:** done
**Closed by:** 8a08585 (merged to main before the integration branch was cut; acceptance checkboxes not individually re-verified)

- [ ] Run Now selects the oldest Salary Payment with `remaining_minor > 0`.
- [ ] Rules with successful or pending Allocations for that payment are excluded.
- [ ] Skipped or failed rules are retried when funds are now available.
- [ ] The run creates a separate Split Execution and snapshots the current rule state.
- [ ] No remaining funds returns `409 no_available_funds`.
- [ ] Concurrent Run Now requests do not double-allocate; a row lock plus unique constraints backstop it.
- [ ] The endpoint requires and honours an `Idempotency-Key`.
