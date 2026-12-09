# 15: Notification event matrix and preferences

**What to build:** Business events write notification rows to the transactional outbox in the same transaction, and a worker delivers email and in-app notifications. The matrix covers welcome and email verification, verification result, salary received, per-disbursement receipt, failed Transfer, split completed, partial, or failed, insufficient funds, upcoming-split reminder, monthly summary, and new-login or security alerts. Notifications dedupe by event key, recipient, and channel. Mandatory notices ignore preferences; optional alerts can be muted.

**Blocked by:** 03 (Password recovery, credential rotation, and data export), 12 (Beneficiary Transfers, retries, and reconciliation)

**Status:** done
**Closed by:** 719ae18 (merged to main before the integration branch was cut; acceptance checkboxes not individually re-verified)

- [ ] Notification rows are written in the same transaction as the business event.
- [ ] Email uses the Resend adapter; in-app notifications use the same table.
- [ ] The full event matrix sends on the correct channels with the correct class.
- [ ] Deduplication by event key, recipient, and channel prevents retry spam.
- [ ] Optional alerts respect notification preferences; mandatory security and compliance notices always send.
- [ ] `GET /notifications`, `POST /notifications/{id}/read`, and `GET/PATCH /notification-preferences` work for the authenticated User.
- [ ] Failed delivery retries without duplicating the notification.
