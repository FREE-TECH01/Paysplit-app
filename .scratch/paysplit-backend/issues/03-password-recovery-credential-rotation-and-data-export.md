# 03: Password recovery, credential rotation, and data export

**What to build:** A User can request a password reset by email, reset with a single-use expiring token, and change their password while authenticated. They can export their data as JSON. New logins and security-sensitive changes raise in-app alerts.

**Blocked by:** 02 (Account registration and session authentication)

**Status:** done
**Closed by:** 03671a4 (merged to main before the integration branch was cut; acceptance checkboxes not individually re-verified)

- [ ] Forgot-password always responds consistently and queues a reset email without revealing whether the email exists.
- [ ] Reset tokens are hashed, expiring, single-use, and a used token cannot be reused.
- [ ] Resetting a password revokes existing sessions.
- [ ] Authenticated password change requires the current password and revokes other sessions.
- [ ] `POST /me/export` returns the authenticated User's data as JSON, excluding secrets, raw identity data, and full account numbers.
- [ ] New logins and security-sensitive changes create in-app alerts.
- [ ] Rate limits apply to password reset and password change endpoints.
