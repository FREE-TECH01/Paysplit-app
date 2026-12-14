# 05: Add `Idempotency-Key` header to OpenAPI spec for `POST /api/v1/admin/pay-ins`

**What to build:** Swagger UI renders the `Idempotency-Key` header field for creating Salary Pay-ins. The contract test passes because the spec matches the router — no more 422 from a missing header that the docs don't advertise.

**Blocked by:** None (can start immediately).

**Status:** implemented

- [x] `openapi.yaml` declares `Idempotency-Key` as a header parameter on `POST /api/v1/admin/pay-ins` (referencing `#/components/parameters/IdempotencyKey`).
- [x] Swagger UI shows the field and accepts the header (served from the embedded spec at `/docs`).
- [x] `contract_test.go` passes — router and spec agree (route inventory unchanged; header is a parameter on an existing route).
- [x] Postman collection regenerated from the updated spec — `postman/paysplit.postman_collection.json` already carries the `Idempotency-Key` header on "Create salary pay-in", now consistent with the spec.
