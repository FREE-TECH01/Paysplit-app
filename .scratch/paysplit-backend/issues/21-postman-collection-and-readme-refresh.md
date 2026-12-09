# 21: Generated Postman collection and README refresh

**What to build:** A Postman collection generated from the committed OpenAPI spec and committed to the repo, plus a README whose prose matches the delivered system: no "walking skeleton" framing, complete error-code list, full endpoint inventory.

**Blocked by:** 20 (API v1 contract alignment)

**Status:** done
**Closed by:** 3d38852, merged to integration/spec-paysplit-backend

- [x] A Postman collection file exists in the repo, generated from `openapi.yaml` (tool and command documented in the README).
- [x] The collection covers every documented route with example requests.
- [x] README no longer describes the repo as a walking skeleton.
- [x] README lists all error codes emitted by `internal/httpapi/errors.go`.
- [x] README endpoint list includes wallets, notifications, transfer retry, run-now, and internal tick.
- [x] Regeneration is reproducible: a documented command regenerates the collection from the spec.
