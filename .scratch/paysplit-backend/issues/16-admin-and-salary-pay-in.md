# 16: Admin and Salary Pay-in

**What to build:** An Admin logs in through a separate admin login that issues an admin-scoped token, with no self-signup. Admins list and search Users, inspect a User, view platform salary transactions, create a test Salary Pay-in, and list and inspect Pay-ins. A confirmed Pay-in becomes a Salary Payment through the same webhook path and triggers the automatic Split Execution. A clearly labelled test-only simulate-credit fallback emits a signed event through that same handler.

**Blocked by:** 05 (Salary Account provisioning), 12 (Beneficiary Transfers, retries, and reconciliation)

**Status:** done
**Closed by:** bbbf818 (merged to main before the integration branch was cut; acceptance checkboxes not individually re-verified)

- [ ] `POST /admin/auth/login` issues an admin-scoped token; User tokens are rejected on admin routes and admin tokens on User routes.
- [ ] Admin list, search, and User detail expose the documented fields without secrets or raw identity data.
- [ ] `GET /admin/salary-transactions` exposes platform salary transactions.
- [ ] `POST /admin/pay-ins` creates a Pay-in intent and returns either a demo-bank link or a pending Pay-in.
- [ ] `GET /admin/pay-ins` and `GET /admin/pay-ins/{id}` report status.
- [ ] A confirmed Pay-in creates exactly one Salary Payment and one automatic Split Execution.
- [ ] simulate-credit is documented as `test_mode` and routes through the signed webhook handler.
- [ ] `GET/PATCH /admin/me` and `POST /admin/me/password` work for the Admin.
- [ ] Admin actions are audit-logged.
