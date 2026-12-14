# 04: Return salary account provisioning errors from KYC approval

**What to build:** When KYC is approved but Salary Account provisioning fails, the error is surfaced to the user instead of being silently logged and swallowed. The user knows their account isn't ready and can retry.

**Blocked by:** None (can start immediately).

**Status:** implemented

- [x] KYC start returns an error when approval triggers a failed Salary Account provisioning — `internal/httpapi/kyc.go` `handleKYCStart` provisions eagerly on approval and returns `provider_unavailable` (503) when provisioning fails.
- [x] KYC status exposes a clear "salary account provisioning failed" signal when provisioning failed — `internal/httpapi/kyc.go` `handleKYCStatus` includes `salary_account_provisioning_failed` and `salary_account_failure_reason` on the KYC state payload.
- [x] A user can retry provisioning after a failed KYC-triggered attempt — `POST /api/v1/salary-account/provision` retries failed accounts (`internal/salary/salary.go` `Retry`).
- [x] Tests cover the failed-provisioning path from KYC approval — `internal/httpapi/salary_test.go` `TestKYCApprovalSurfacesProvisioningFailure`.
