# 26: Direct guards and tests for wallet/beneficiary invariants

**What to build:** Invariants currently enforced only indirectly get direct enforcement and dedicated tests: soft-deleted Wallets cannot receive new Allocations; historical Allocations keep their snapshots after Beneficiary deletion; beneficiary account numbers never reach logs; and the Beneficiary delete guard is proven end-to-end with a real Split Rule.

**Blocked by:** 08 (Wallets and wallet return), 09 (Beneficiaries)

**Status:** done
**Closed by:** 5e3e4fb, merged to integration/spec-paysplit-backend

- [x] Split execution refuses to post to a soft-deleted Wallet directly, with a test that deletes the wallet and attempts an allocation.
- [x] A test asserts transaction history and allocation snapshots remain intact after Beneficiary and Split Rule deletion.
- [x] Allocation snapshots include enough beneficiary detail (name, masked account) that history survives deletion.
- [x] A log-leak test hits real beneficiary endpoints and asserts full account numbers never appear in logs.
- [x] The Beneficiary delete guard has an e2e test with a real Split Rule, mirroring the wallet test at `internal/httpapi/splitrules_test.go:107`.
