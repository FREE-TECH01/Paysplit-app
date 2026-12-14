# 01: Fix EnsureSeeded to not overwrite admin password on conflict

**What to build:** An admin password changed via `POST /api/v1/admin/me/password` survives service restarts. The `ADMIN_PASSWORD` env var only seeds the initial admin account — it never overwrites an existing password hash on subsequent starts.

**Blocked by:** None (can start immediately).

**Status:** implemented

- [x] `EnsureSeeded` only sets `password_hash` on insert, not on conflict
- [x] Restarting the service with `ADMIN_PASSWORD` set does not change an existing admin's password
- [x] An admin who changed their password via the API can still log in after a redeploy
- [x] Tests pass for the insert path (new admin created) and the conflict path (existing admin unchanged)
