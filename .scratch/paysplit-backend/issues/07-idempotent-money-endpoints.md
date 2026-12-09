# 07: Idempotent money endpoints

**What to build:** Manual money endpoints accept an `Idempotency-Key` and behave deterministically under retry. Same key with the same body replays the stored response with `Idempotent-Replayed: true`; same key with a different body returns `409 idempotency_conflict`; keys and stored responses expire after 24 hours.

**Blocked by:** 02 (Account registration and session authentication)

**Status:** done
**Closed by:** fd59aeb (merged to main before the integration branch was cut; acceptance checkboxes not individually re-verified)

- [ ] A missing `Idempotency-Key` on a protected money endpoint returns `validation_error`.
- [ ] Same key with the same body replays the original status, body, and `Idempotent-Replayed: true`.
- [ ] Same key with a different request body returns `409 idempotency_conflict` with no side effects.
- [ ] Keys are scoped by User and route and stored with a request hash.
- [ ] Keys expire after 24 hours and are removable by a daily cleanup job.
- [ ] Concurrent requests with the same key do not execute the action twice.
