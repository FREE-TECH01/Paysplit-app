# 22: Working demo script and usable seed data

**What to build:** `demo.sh` runs end to end against a local server: valid bash, correct base URL, and a 3–5 minute flow covering register, email verification, KYC, Salary Account, salary credit, split execution, beneficiary Transfer, and receipt. `seed.sql` produces accounts that can actually log in and is wired into the documented setup.

**Blocked by:** 20 (API v1 contract alignment)

**Status:** done
**Closed by:** 9972130 + 64da6bc, merged to integration/spec-paysplit-backend as 6b74f7e

- [x] `bash -n demo.sh` passes (SQL comment syntax removed from the shell header).
- [x] `BASE_URL` matches the actual router mount path.
- [x] The demo performs email verification before gated actions and waits for the server using the existing `wait_for_server` helper.
- [x] Salary credit happens before the split run; the flow ends with a beneficiary Transfer and a receipt fetch.
- [x] Pay-in responses are parsed correctly (`pay_in.id`, not `id`).
- [x] Seed users have real Argon2id password hashes so seeded accounts can log in.
- [x] `seed.sql` is referenced from the README setup instructions and applies cleanly to a fresh database.
- [x] The full demo runs green against a locally started server.
