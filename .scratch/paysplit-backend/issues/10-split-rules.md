# 10: Split Rules

**What to build:** A User creates Split Rules that target exactly one Destination (Wallet or Beneficiary) with exactly one method: fixed amount in kobo or percentage in basis points. Rules have priority 1 to 10 and follow draft to active, active to paused, paused to active, and finally deleted. Only one non-deleted rule may exist per Destination. Activation rejects active percentage rules above 100% with `422 over_allocated`, allows fixed rules beside a 100% set with a warning, and is blocked for unverified Users.

**Blocked by:** 08 (Wallets and Wallet Return), 09 (Beneficiaries)

**Status:** done
**Closed by:** 9b62e88 (merged to main before the integration branch was cut; acceptance checkboxes not individually re-verified)

- [ ] Create rejects a rule with both or neither Destination and with both or neither method using `validation_error`.
- [ ] Only one non-deleted rule per Destination is allowed, enforced by the database.
- [ ] Priority is 1 to 10; ordering is priority, creation time, then ID.
- [ ] Activate, pause, resume, and delete transitions are enforced.
- [ ] Activation rejects active percentage totals above 100% with `over_allocated`.
- [ ] Fixed rules do not count toward the percentage cap; a 100% set plus a fixed rule is allowed with a warning in the response.
- [ ] Activation is blocked with `kyc_required` for unverified Users.
- [ ] Draft rules are configurable while unverified.
