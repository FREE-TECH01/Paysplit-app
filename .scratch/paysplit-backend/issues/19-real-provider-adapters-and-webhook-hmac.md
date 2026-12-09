# 19: Real provider adapters and webhook HMAC verification

**What to build:** The Dojah `VerificationProvider` and Paystack `PaymentProvider` adapters exist for real, selected at startup via configuration. Both salary and transfer webhooks verify provider signatures cryptographically (HMAC-SHA512 for Paystack, Dojah's scheme) instead of the fake adapter's plaintext shared-secret header compare. The KYC approval path models "identity found" explicitly. A production config (which forbids fake providers) can boot.

**Blocked by:** 04 (KYC verification and eligibility gating), 06 (Salary payment ingestion), 12 (Beneficiary transfers)

**Status:** done
**Closed by:** 1abe76c, merged to integration/spec-paysplit-backend as f792e4d

- [x] A real Dojah adapter implements `VerificationProvider` and is selectable via config; `internal/providers/providers.go` no longer returns "not implemented yet".
- [x] A real Paystack adapter implements `PaymentProvider` (DVA provisioning, bank resolution, transfers) and is selectable via config.
- [x] Salary webhook verification uses HMAC-SHA512 over the raw body with the configured secret; invalid signatures are rejected with 401. No plaintext-header comparison remains on the real path.
- [x] Transfer webhook verification uses the same HMAC scheme; `transfer.success`, `transfer.failed`, and `transfer.reversed` are signature-verified.
- [x] KYC approval requires identity-found AND selfie match at or above threshold; "identity found" is an explicit field on `VerificationResult`.
- [x] Webhook failure classification distinguishes timeout and provider 5xx from other failures on the real HTTP path.
- [x] A production config with real provider names boots without tripping the fake-provider guard.
- [x] Adapter tests cover signature accept/reject against recorded fixture payloads; fakes remain available for local dev and CI.
