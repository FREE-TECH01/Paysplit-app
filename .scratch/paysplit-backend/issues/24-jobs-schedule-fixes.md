# 24: Job schedule fixes — monthly summary pinning and ledger reconciliation

**What to build:** The monthly summary job fires on the 1st of the month, not the first tick of any month. The daily ledger-vs-provider reconciliation scheduled work from the spec exists as a job kind with its own cadence.

**Blocked by:** 17 (Jobs, scheduler, and lifecycle cleanup)

**Status:** done
**Closed by:** 3528a9a, merged as 177725e
**Deviation:** the 1st-pinning was later REVERTED (e7cfbec) to restore catch-up. The monthly summary is now due from the 1st onward, deduped per Lagos month, so a tick on the 2nd+ fires it if that month has not yet been sent. This departs from the literal wording above; it restores the behaviour the replaced code documented.

- [x] Monthly summary is due only on the 1st (Africa/Lagos); a tick on the 2nd or later does not fire it. Schedule logic tested at month boundaries.
- [x] A ledger-vs-provider reconciliation job kind exists with a daily cadence, following the existing schedule-window pattern.
- [x] Reconciliation mismatches surface through the existing reconciliation issue + alert path.
