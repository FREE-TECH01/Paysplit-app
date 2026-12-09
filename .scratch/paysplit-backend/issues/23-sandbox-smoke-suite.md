# 23: Sandbox smoke suite

**What to build:** An opt-in smoke suite that exercises the real Dojah and Paystack sandboxes: KYC verification, Salary Account provisioning, bank resolution, a happy-path Transfer, and a real webhook payload shape. It runs only when sandbox credentials are present and skips otherwise, so CI stays green without secrets.

**Blocked by:** 19 (Real provider adapters and webhook HMAC verification)

**Status:** done (suite never run against a real sandbox)
**Closed by:** b19ab59, merged to integration/spec-paysplit-backend as 4ca8837

- [x] Smoke tests are tagged (build tag or env-gated) and skipped when sandbox credentials are absent.
- [x] Coverage: Dojah verification, Paystack DVA provisioning, bank resolution, happy-path Transfer, and a recorded real webhook payload shape.
- [x] CI workflow runs the suite when sandbox secrets are configured and skips otherwise.
- [x] Credentials come only from environment variables; nothing sensitive is committed.
