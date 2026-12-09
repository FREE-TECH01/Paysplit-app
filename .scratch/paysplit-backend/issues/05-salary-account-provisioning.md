# 05: Salary Account provisioning

**What to build:** A verified User gets a dedicated Paystack test-mode Salary Account automatically. They can see the account number, account name, bank name, and status; retry provisioning after a failure; and set an expected salary day. A newly provisioned account starts with a zero balance.

**Blocked by:** 04 (KYC verification and eligibility gating)

**Status:** done
**Closed by:** ca82a4e (merged to main before the integration branch was cut; acceptance checkboxes not individually re-verified)

- [ ] A verified User's Salary Account is provisioned through the `PaymentProvider` port exactly once per User, or reused if already present.
- [ ] `GET /salary-account` returns account number, account name, bank name, status, and expected salary day.
- [ ] Provisioning status moves pending to active on success and pending to failed on provider failure.
- [ ] `POST /salary-account/provision` retries a failed account and is rejected when already active.
- [ ] `PATCH /salary-account/expected-date` validates and stores the expected salary day.
- [ ] `GET /salary-account/balance` returns a zero balance with currency `NGN` for a new account.
- [ ] Unverified Users receive `kyc_required`.
