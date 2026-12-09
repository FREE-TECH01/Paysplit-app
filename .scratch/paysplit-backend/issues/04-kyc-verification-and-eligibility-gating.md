# 04: KYC verification and eligibility gating

**What to build:** A User starts KYC with either a BVN or NIN plus a base64 selfie. The Dojah adapter returns a normalized result: approved, action_required, rejected, pending_review, or provider_unavailable. The User sees their Verification Status and failure reason, gets up to three attempts for retryable failures, and terminal rejection is distinct. Raw identifier and selfie are discarded after the provider call; only the masked identifier, SHA-256 hash, provider reference, and result remain. A signed Dojah webhook resolves pending results. Restricted Financial Actions return `kyc_required` until approved.

**Blocked by:** 02 (Account registration and session authentication)

**Status:** done
**Closed by:** e4f15d1 (merged to main before the integration branch was cut; acceptance checkboxes not individually re-verified)

- [ ] `POST /kyc/start` and `POST /kyc/verify` accept BVN or NIN plus a selfie and call the `VerificationProvider` port.
- [ ] Approval requires identity found and a selfie match at or above the configured threshold.
- [ ] `action_required` allows retries up to three attempts; exhausted attempts become `rejected`.
- [ ] Terminal rejection is reported distinctly from a retryable failure.
- [ ] Pending results are updated by the signed Dojah webhook, deduplicated by provider reference.
- [ ] The raw identifier and selfie are not stored or logged; only the masked value, hash, provider reference, and result are retained.
- [ ] `GET /kyc/status` reports Verification Status and the failure reason.
- [ ] Unverified Users receive `kyc_required` from restricted actions but can still configure Wallets, Beneficiaries, and draft Split Rules.
