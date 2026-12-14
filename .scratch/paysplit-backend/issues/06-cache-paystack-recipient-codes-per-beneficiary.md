# 06: Cache Paystack recipient codes per beneficiary

**What to build:** The Paystack transfer recipient code is stored on the Beneficiary row at creation time. Subsequent transfers reuse the cached code instead of calling `POST /beneficiary` every time, avoiding orphaned recipient records and ambiguous transfer state.

**Blocked by:** None (can start immediately).

**Status:** implemented

- [x] Beneficiary creation stores the Paystack recipient code alongside the encrypted account number — `migrations/000020_beneficiary_recipient_code` adds `recipient_code TEXT` to `beneficiaries`; `internal/beneficiaries/beneficiaries.go` carries `Beneficiary.RecipientCode` and `PayoutDetails.RecipientCode`.
- [x] Transfer initiation reuses the cached recipient code instead of creating a new Paystack recipient — `internal/providers/paystack.go` `recipientCode` returns the cached code when set; `internal/transfers/transfers.go` `InitiateAt` passes `details.RecipientCode` and caches a newly created code back to the row via `RecordRecipientCode`.
- [x] A migration backfills recipient codes for existing beneficiaries where possible — `000020` adds the nullable column; existing beneficiaries are populated on their first transfer rather than failing outright.
- [x] Tests cover create-with-recipient-code and transfer-reuse-cached-code paths — `internal/beneficiaries/beneficiaries_test.go` `TestBeneficiaryRecipientCodeIsCached`; port contracts in `internal/provider/provider.go`, `internal/provider/fake/fake.go`.
