# 09: Beneficiaries

**What to build:** A User adds a Beneficiary with bank, account number, category, and narration. PaySplit resolves the account name through Paystack and requires success, stores the full account number encrypted with AES-256-GCM, and returns only a masked value. Users can list, inspect, update, soft-delete, and look up accounts. Bank codes are validated against a cached bank list. Deletion is blocked while a non-deleted Split Rule targets the Beneficiary.

**Blocked by:** 02 (Account registration and session authentication)

**Status:** done
**Closed by:** 6699481 (merged to main before the integration branch was cut; acceptance checkboxes not individually re-verified)

- [ ] Create and update call the `PaymentProvider` account-resolution port and reject unresolved accounts.
- [ ] The bank code is validated against the cached provider bank list.
- [ ] The full account number is encrypted at rest and never returned; responses show only the masked value.
- [ ] `GET /beneficiaries`, `POST /beneficiaries`, and `GET/PATCH/DELETE /beneficiaries/{id}` work for the authenticated User.
- [ ] `POST /beneficiaries/lookup` returns the resolved account name.
- [ ] Delete is soft and blocked with `destination_in_use` while a non-deleted Split Rule targets the Beneficiary.
- [ ] Historical Allocations and transactions keep their snapshots after deletion.
- [ ] Raw account numbers are not logged.
