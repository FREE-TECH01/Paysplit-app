# 27: UTC timestamp normalization across API responses

**What to build:** Every timestamp the API emits is RFC 3339 in UTC. Three sites format local-time values: notification read/unread timestamps, the history statement boundary, and the wallet transactions cursor.

**Blocked by:** None (can start immediately)

**Status:** done
**Closed by:** 81803f8, merged to integration/spec-paysplit-backend as 2eb40dc

- [x] `internal/httpapi/notifications.go` timestamps are normalized to UTC before formatting.
- [x] `internal/httpapi/history.go` statement boundary timestamp is normalized to UTC.
- [x] `internal/httpapi/wallet.go` transaction timestamp is normalized to UTC.
- [x] A shared formatting helper is used so future handlers cannot drift; a test asserts the `Z`/offset suffix on each affected endpoint.
