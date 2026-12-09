# 02: Account registration and session authentication

**What to build:** A new User registers with name, email, and password, receives a verification email, verifies the address, logs in, receives a short-lived access token and a rotating refresh token, can read and update their profile, and can log out. Refresh rotation is enforced: replaying an old refresh token revokes the session and raises a security alert. Verification emails are written to the transactional outbox in the same transaction as registration.

**Blocked by:** 01 (Walking skeleton and test seam)

**Status:** done
**Closed by:** 16ab75c (merged to main before the integration branch was cut; acceptance checkboxes not individually re-verified)

- [ ] Registration creates exactly one User with a lowercased unique email and an Argon2id password hash.
- [ ] The verification email is queued in the outbox in the same transaction as registration; resend works and expires old tokens.
- [ ] Email verification tokens are hashed, expiring, and single-use.
- [ ] Login returns a 15-minute access token and a 30-day refresh token; the refresh token is stored only as a hash.
- [ ] Refresh rotates the token; reuse of a rotated token revokes the session and creates a security alert.
- [ ] Logout revokes the current session.
- [ ] `GET /me` and `PATCH /me` return and update only the authenticated User's profile.
- [ ] Protected routes reject missing or invalid bearer tokens with `unauthorized`.
- [ ] Rate limits apply to registration, login, refresh, and verification.
