# 08: Wallets and Wallet Return

**What to build:** A User creates Wallets with a name, category, optional target, and description; lists and inspects them; updates them; and deletes them only when the balance is zero and no non-deleted Split Rule targets them. Wallet Return moves all or part of a Wallet balance back to the Salary Account through the Ledger.

**Blocked by:** 06 (Salary Payment ingestion and ledger-backed balance)

**Status:** done
**Closed by:** af2793f (merged to main before the integration branch was cut; acceptance checkboxes not individually re-verified)

- [ ] Wallet create, list, inspect, and update work for the authenticated User; active name is unique per User.
- [ ] Delete is blocked with `destination_in_use` while a non-deleted Split Rule targets the Wallet.
- [ ] Delete is blocked while the Wallet balance is greater than zero.
- [ ] Wallet balances are derived from Postings.
- [ ] Wallet Return requires an `Idempotency-Key`, moves the requested amount from `WALLET:{wallet}` to `SALARY_ACCOUNT:{user}`, and is visible in history.
- [ ] `GET /wallets/{id}/transactions` lists the Wallet's movements.
- [ ] Soft-deleted Wallets cannot receive new Allocations.
