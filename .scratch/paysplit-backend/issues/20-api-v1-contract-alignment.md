# 20: API v1 contract alignment (OpenAPI, Swagger UI, demo base path)

**What to build:** One decision on the `/api/v1` prefix, applied consistently. Either the router mounts everything under `/api/v1` or the contract, Swagger UI, and demo lose it — today `openapi.yaml`, `docs/swagger-ui.html`, and `demo.sh` all assume a prefix the Chi router does not mount. The committed OpenAPI spec then matches the implementation in both directions: every route documented, nothing phantom.

**Blocked by:** None (can start immediately)

**Status:** done
**Closed by:** b0db787+acba705, merged to integration/spec-paysplit-backend as 544aec3 (decision: mount /api/v1 per spec section 16)

- [x] The prefix question is decided once and applied to router, `openapi.yaml`, `docs/swagger-ui.html`, and `demo.sh` consistently.
- [x] All implemented routes appear in the spec: `/wallets*` including `/{id}/return`, `/me`, `/me/password`, `/me/export`, `/auth/resend-verification`, `/kyc/verify`, `/kyc/retry`, `/transfers/{id}/retry`, `/split-rules/{id}/pause`, `/split-rules/{id}/resume`, `/internal/tick`.
- [x] Phantom routes removed: `GET /splits` and `GET /splits/{id}` do not exist and must not be documented.
- [x] Transfer retry is documented as `POST /transfers/{id}/retry`, matching the implementation.
- [x] Idempotency is documented as the `Idempotency-Key` request header, not a body field.
- [x] The error component documents `request_id` where the implementation actually places it.
- [x] Swagger UI at `/docs` loads the served spec URL successfully; doc handlers use relative paths so they work inside the container image.
- [x] A test or CI check fails when a registered route is missing from the spec (route enumeration vs spec paths).
