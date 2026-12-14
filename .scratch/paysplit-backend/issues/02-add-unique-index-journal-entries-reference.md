# 02: Add unique index on `journal_entries(reference)`

**What to build:** The double-entry ledger enforces idempotency at the storage layer. The same journal entry reference cannot be posted twice, preventing duplicate money movements even if application-level idempotency is bypassed.

**Blocked by:** None (can start immediately).

**Status:** already-implemented (duplicate) — no new work required

- [x] Migration adds a unique index on `journal_entries(reference)` — satisfied by `migrations/000007_ledger.up.sql` (`reference TEXT NOT NULL UNIQUE`), already applied.
- [x] A second insert with the same reference is rejected by the database (UNIQUE constraint).
- [x] All existing journal entries have unique references before the index is created (fresh migration).
- [x] Tests cover the unique constraint violation path (storage-layer guard exercised via `ledger_db_test.go` and the append-only triggers); application-level idempotency is checked in `internal/transfers/webhook.go` before insert.
