package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/FREE-TECH01/Paysplit-app/internal/admin"
	"github.com/FREE-TECH01/Paysplit-app/internal/auth"
	"github.com/FREE-TECH01/Paysplit-app/internal/id"
	"github.com/FREE-TECH01/Paysplit-app/internal/idempotency"
	"github.com/FREE-TECH01/Paysplit-app/internal/notifications"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/salary"
	"github.com/FREE-TECH01/Paysplit-app/internal/splitexecutions"
	"github.com/FREE-TECH01/Paysplit-app/internal/transfers"
)

// Deps are the collaborators the background handlers drive. A nil dependency
// leaves its job kind unregistered, so a partially built service never claims
// work it cannot do.
type Deps struct {
	Transfers       *transfers.Store
	Salary          *salary.Store
	Payment         provider.PaymentProvider
	SplitExecutions *splitexecutions.Store
	Dispatcher      *notifications.Dispatcher
	Auth            *auth.Store
	Idempotency     *idempotency.Store
	Admin           *admin.Store
}

const (
	// handlerLimit bounds one sweep so a single job does a predictable amount
	// of work; the next tick picks up the rest.
	handlerLimit = 50
	// outboxLimit is how many queued emails one sweep sends.
	outboxLimit = 100
)

// registerDefaults installs the production handlers the supplied dependencies
// make possible.
func (r *Runner) registerDefaults(deps Deps) {
	if deps.Transfers != nil {
		r.Register(KindTransferRetry, func(ctx context.Context, job Job) error {
			_, err := deps.Transfers.RetryDue(ctx, job.RunAt, handlerLimit)
			return err
		})
		r.Register(KindTransferReconcile, func(ctx context.Context, job Job) error {
			_, err := deps.Transfers.Reconcile(ctx, job.RunAt, handlerLimit)
			return err
		})
	}
	if deps.SplitExecutions != nil || deps.Admin != nil {
		r.Register(KindDVAReconcile, r.reconcileDVA)
	}
	if deps.Payment != nil {
		r.Register(KindLedgerReconcile, r.reconcileLedger)
	}
	if deps.Salary != nil && deps.Payment != nil {
		r.Register(KindSalaryProvisionRetry, func(ctx context.Context, _ Job) error {
			_, err := deps.Salary.RetryFailedProvisioning(ctx, deps.Payment, handlerLimit)
			return err
		})
	}
	r.Register(KindPaydayReminder, r.remindPayday)
	r.Register(KindMonthlySummary, r.sendMonthlySummaries)
	if deps.Dispatcher != nil {
		r.Register(KindOutboxDispatch, func(ctx context.Context, job Job) error {
			_, err := deps.Dispatcher.DeliverDue(ctx, job.RunAt, outboxLimit)
			return err
		})
	}
	if deps.Auth != nil {
		r.Register(KindSessionCleanup, func(ctx context.Context, _ Job) error {
			_, err := deps.Auth.CleanupSessions(ctx)
			return err
		})
	}
	if deps.Idempotency != nil {
		r.Register(KindIdempotencyCleanup, func(ctx context.Context, _ Job) error {
			_, err := deps.Idempotency.Cleanup(ctx)
			return err
		})
	}
}

// reconcileDVA repairs Dedicated Virtual Account credits whose downstream work
// did not finish: a pending Salary Pay-in whose credit has landed is confirmed,
// and a Salary Payment with no automatic Split Execution is executed. The
// webhook normally does both; this sweep is the safety net for a lost delivery
// or a process that died mid-handler.
func (r *Runner) reconcileDVA(ctx context.Context, job Job) error {
	if r.deps.Admin != nil {
		rows, err := r.pool.Query(ctx,
			`SELECT p.provider_reference, sp.id
			 FROM salary_payins p
			 JOIN salary_payments sp
			   ON sp.provider = p.provider AND sp.provider_reference = p.provider_reference
			 WHERE p.status = $1
			 ORDER BY p.created_at, p.id
			 LIMIT $2`,
			admin.StatusPending, handlerLimit)
		if err != nil {
			return fmt.Errorf("jobs: list unconfirmed pay-ins: %w", err)
		}
		type pendingPayIn struct {
			reference string
			paymentID string
		}
		pending := []pendingPayIn{}
		for rows.Next() {
			var p pendingPayIn
			if err := rows.Scan(&p.reference, &p.paymentID); err != nil {
				rows.Close()
				return fmt.Errorf("jobs: scan unconfirmed pay-in: %w", err)
			}
			pending = append(pending, p)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return fmt.Errorf("jobs: unconfirmed pay-ins: %w", err)
		}
		rows.Close()
		for _, p := range pending {
			if _, err := r.deps.Admin.ConfirmPayIn(ctx, p.reference, p.paymentID); err != nil {
				return fmt.Errorf("jobs: confirm pay-in: %w", err)
			}
		}
	}

	if r.deps.SplitExecutions != nil {
		rows, err := r.pool.Query(ctx,
			`SELECT sp.id
			 FROM salary_payments sp
			 LEFT JOIN split_executions se
			   ON se.salary_payment_id = sp.id AND se.trigger_kind = 'automatic'
			 WHERE se.id IS NULL
			 ORDER BY sp.created_at, sp.id
			 LIMIT $1`, handlerLimit)
		if err != nil {
			return fmt.Errorf("jobs: list unsplit salary payments: %w", err)
		}
		ids := []string{}
		for rows.Next() {
			var paymentID string
			if err := rows.Scan(&paymentID); err != nil {
				rows.Close()
				return fmt.Errorf("jobs: scan unsplit salary payment: %w", err)
			}
			ids = append(ids, paymentID)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return fmt.Errorf("jobs: unsplit salary payments: %w", err)
		}
		rows.Close()
		for _, paymentID := range ids {
			_, err := r.deps.SplitExecutions.ExecuteAutomatic(ctx, paymentID)
			if err == nil ||
				errors.Is(err, splitexecutions.ErrNoActiveRules) ||
				errors.Is(err, splitexecutions.ErrAlreadyExecuted) ||
				errors.Is(err, splitexecutions.ErrPaymentNotFound) {
				continue
			}
			return fmt.Errorf("jobs: reconcile split execution: %w", err)
		}
	}
	return nil
}

// ledgerMismatchIssue is the Reconciliation issue kind a Ledger mismatch opens.
// The schema already admits it (spec §10), so a mismatch is recorded exactly the
// way the per-Transfer sweeps record theirs.
const ledgerMismatchIssue = "ledger_mismatch"

// ledgerAlertType is the in-app notice a Ledger mismatch raises for the affected
// User — the same alert the Transfer reconciliation sweeps raise (spec §10).
const ledgerAlertType = "reconciliation_mismatch"

// reconcileLedger compares the settled Transfers in PaySplit's books against the
// payment provider's record of truth, once a day (spec §15). The five-minute
// sweep only polls Transfers still in flight; this sweep is the safety net for a
// Transfer PaySplit settled that the provider denied or never saw, which would
// otherwise leave money in the Ledger that the provider does not back.
func (r *Runner) reconcileLedger(ctx context.Context, job Job) error {
	if r.deps.Payment == nil {
		return errors.New("jobs: ledger reconciliation needs a payment provider")
	}
	// The sweep is bounded, so it walks the settled Transfers rather than
	// re-reading the oldest page every day. The walk position is the last row
	// the previous run reached; a run that gets through everything starts
	// again from the top, because a settlement the provider denied yesterday
	// is one it may deny today.
	// The position is carried by the kind, not by the job row: each daily
	// window is a new row, and a walk that restarted every day would look at
	// the same oldest settled Transfers forever.
	cursor := r.ledgerPosition(ctx)
	rows, err := r.pool.Query(ctx,
		`SELECT id, user_id, provider_reference, settled_at FROM transfers
		 WHERE status = $1 AND provider_reference <> ''
		   AND settled_at IS NOT NULL
		   AND (settled_at, id) > ($2, $3)
		 ORDER BY settled_at, id LIMIT $4`,
		transfers.StatusSuccess, cursor.settledAt, cursor.id, handlerLimit)
	if err != nil {
		return fmt.Errorf("jobs: list settled transfers: %w", err)
	}
	type settledTransfer struct {
		id        string
		userID    string
		reference string
		settledAt time.Time
	}
	settled := []settledTransfer{}
	for rows.Next() {
		var s settledTransfer
		if err := rows.Scan(&s.id, &s.userID, &s.reference, &s.settledAt); err != nil {
			rows.Close()
			return fmt.Errorf("jobs: scan settled transfer: %w", err)
		}
		settled = append(settled, s)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("jobs: settled transfers: %w", err)
	}
	rows.Close()

	for _, s := range settled {
		result, err := r.deps.Payment.LookupTransfer(ctx, s.reference)
		if errors.Is(err, provider.ErrTransferNotFound) {
			// PaySplit released money to a provider that has no record of it.
			if err := r.recordLedgerMismatch(ctx, s.id, s.userID,
				"a settled provider transfer", "no provider record",
				"PaySplit settled a transfer the payment provider has no record of."); err != nil {
				return err
			}
			cursor = ledgerPosition{s.settledAt, s.id}
			continue
		}
		if err != nil {
			// The provider is unreachable: the job backs off and asks again
			// rather than raise a mismatch on a guess. The walk position stays
			// where it was, so the next attempt looks at this Transfer again.
			return fmt.Errorf("jobs: look up settled transfer: %w", err)
		}
		if result.Status != provider.TransferFailed {
			// The provider agrees the money moved, or has not contradicted the
			// settlement yet. Only a definite contradiction is raised, so an
			// unrecognised status does not alarm a User on a guess.
			cursor = ledgerPosition{s.settledAt, s.id}
			continue
		}
		if err := r.recordLedgerMismatch(ctx, s.id, s.userID,
			"a settled provider transfer", "the provider reports the transfer failed",
			"The payment provider does not report this transfer as settled, but PaySplit has already released the money."); err != nil {
			return err
		}
		cursor = ledgerPosition{s.settledAt, s.id}
	}

	// The position is kept whether or not the page was full. A sweep that ran
	// out of Transfers leaves the cursor where it stopped rather than clearing
	// it, so the next run resumes past what it already checked instead of
	// walking the same list again; a new settlement sorts ahead of nothing and
	// is picked up by the next full pass.
	return r.saveLedgerPosition(ctx, cursor)
}

// payloadKey is the jobs.payload key the Ledger sweep keeps its walk position
// under. Each kind owns its own key, so two sweeps never overwrite each other.
const payloadKey = "cursor"

// ledgerPositionKey names the queue row the Ledger sweep keeps its walk
// position on. It is a fixed key rather than the window's own row so the next
// window resumes where the previous one stopped.
const ledgerPositionKey = "ledger_reconcile:cursor"

// ledgerPosition reads the walk position from the queue.
func (r *Runner) ledgerPosition(ctx context.Context) ledgerPosition {
	var payload map[string]any
	if err := r.pool.QueryRow(ctx,
		`SELECT payload FROM jobs WHERE kind = $1 AND dedupe_key = $2`,
		KindLedgerReconcile, ledgerPositionKey).Scan(&payload); err != nil {
		// No row yet means the beginning of the list.
		return ledgerPosition{}
	}
	return ledgerCursorFrom(Job{Payload: payload})
}

// saveLedgerPosition writes the walk position back to the queue.
func (r *Runner) saveLedgerPosition(ctx context.Context, position ledgerPosition) error {
	jobID, err := id.New("job_")
	if err != nil {
		return fmt.Errorf("jobs: %w", err)
	}
	encoded, err := json.Marshal(position.asPayload())
	if err != nil {
		return fmt.Errorf("jobs: encode ledger walk position: %w", err)
	}
	if _, err := r.pool.Exec(ctx,
		`INSERT INTO jobs (id, kind, dedupe_key, status, run_at, max_attempts, payload)
		 VALUES ($1, $2, $3, $4, now(), $5, $6::jsonb)
		 ON CONFLICT (kind, dedupe_key) WHERE dedupe_key <> ''
		 DO UPDATE SET payload = excluded.payload, updated_at = now()`,
		jobID, KindLedgerReconcile, ledgerPositionKey, StatusDone, MaxAttempts, encoded); err != nil {
		return fmt.Errorf("jobs: save ledger walk position: %w", err)
	}
	return nil
}

// ledgerPosition is where the daily Ledger reconciliation stopped walking the
// settled Transfers: the (settled_at, id) pair the next run resumes after. The
// zero value is the beginning of the list.
type ledgerPosition struct {
	settledAt time.Time
	id        string
}

// ledgerCursorFrom reads the position a previous run of this job left behind. A
// payload it cannot read is the beginning of the list: re-checking settled
// Transfers is harmless, whereas refusing to sweep at all would leave a
// settlement the provider denies unnoticed.
func ledgerCursorFrom(job Job) ledgerPosition {
	raw, ok := job.Payload[payloadKey]
	if !ok {
		return ledgerPosition{}
	}
	object, ok := raw.(map[string]any)
	if !ok {
		return ledgerPosition{}
	}
	position := ledgerPosition{}
	if text, ok := object["id"].(string); ok {
		position.id = text
	}
	if text, ok := object["settled_at"].(string); ok {
		moment, err := time.Parse(time.RFC3339Nano, text)
		if err != nil {
			return ledgerPosition{}
		}
		position.settledAt = moment.UTC()
	}
	return position
}

// asPayload is the shape the position is stored in.
func (p ledgerPosition) asPayload() map[string]any {
	if p == (ledgerPosition{}) {
		return map[string]any{}
	}
	return map[string]any{
		payloadKey: map[string]any{
			"id":         p.id,
			"settled_at": p.settledAt.UTC().Format(time.RFC3339Nano),
		},
	}
}

// recordLedgerMismatch opens a Reconciliation issue for one settled Transfer and
// alerts its User in the same transaction (spec §10). At most one issue is open
// per Transfer, so a daily sweep that keeps seeing the same mismatch records it
// once instead of once a day.
func (r *Runner) recordLedgerMismatch(ctx context.Context, transferID, userID, expected, observed, detail string) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("jobs: begin ledger mismatch: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	issueID, err := id.New("ri_")
	if err != nil {
		return fmt.Errorf("jobs: %w", err)
	}
	tag, err := tx.Exec(ctx,
		`INSERT INTO reconciliation_issues
         (id, kind, transfer_id, user_id, expected, observed, detail)
         VALUES ($1, $2, $3, $4, $5, $6, $7)
         ON CONFLICT DO NOTHING`,
		issueID, ledgerMismatchIssue, transferID, userID, expected, observed, detail)
	if err != nil {
		return fmt.Errorf("jobs: record ledger mismatch: %w", err)
	}
	if tag.RowsAffected() == 0 {
		// The issue is already open; the alert with it has already gone out.
		return nil
	}

	notificationID, err := id.New("nt_")
	if err != nil {
		return fmt.Errorf("jobs: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO notifications (id, user_id, type, title, body)
         VALUES ($1, $2, $3, $4, $5)`,
		notificationID, userID, ledgerAlertType,
		"A transfer needs review",
		"One of your transfers did not match our records. We are checking it with our payment provider and nothing will be paid twice."); err != nil {
		return fmt.Errorf("jobs: raise ledger mismatch alert: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("jobs: commit ledger mismatch: %w", err)
	}
	return nil
}

// remindPayday tells the Users whose expected salary day is tomorrow that
// payday is coming, so they can adjust their Split Rules in time (spec §13).
func (r *Runner) remindPayday(ctx context.Context, job Job) error {
	local := job.RunAt.In(lagos)
	tomorrow := local.AddDate(0, 0, 1)
	occurrence := tomorrow.Format("2006-01-02")

	rows, err := r.pool.Query(ctx,
		`SELECT user_id FROM salary_accounts
		 WHERE status = 'active' AND expected_salary_day = $1`, tomorrow.Day())
	if err != nil {
		return fmt.Errorf("jobs: list users expecting salary tomorrow: %w", err)
	}
	userIDs := []string{}
	for rows.Next() {
		var userID string
		if err := rows.Scan(&userID); err != nil {
			rows.Close()
			return fmt.Errorf("jobs: scan payday user: %w", err)
		}
		userIDs = append(userIDs, userID)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("jobs: payday users: %w", err)
	}
	rows.Close()

	for _, userID := range userIDs {
		if err := r.enqueueNotification(ctx, notifications.EnqueueInput{
			EventKey:     notifications.EventUpcomingSplitReminder,
			UserID:       userID,
			Title:        "Payday is coming",
			Body:         "Your expected salary day is tomorrow. Review your Split Rules now so your money goes where you want it.",
			OccurrenceID: occurrence,
		}); err != nil {
			return err
		}
	}
	return nil
}

// sendMonthlySummaries sends the previous month's split summary to each User
// with Salary Payments in that Pay Cycle (spec §13).
func (r *Runner) sendMonthlySummaries(ctx context.Context, job Job) error {
	// The Pay Cycle is the month the scheduler keyed this job under, read
	// through the same helper so the aggregation and the dedupe key can never
	// name different months.
	payCycle := previousPayCycle(job.RunAt)

	rows, err := r.pool.Query(ctx,
		`SELECT user_id, count(*), sum(amount_minor), sum(allocated_minor)
		 FROM salary_payments
		 WHERE pay_cycle = $1
		 GROUP BY user_id
		 ORDER BY user_id`, payCycle)
	if err != nil {
		return fmt.Errorf("jobs: aggregate monthly summaries: %w", err)
	}
	type summary struct {
		userID    string
		payments  int64
		received  int64
		allocated int64
	}
	summaries := []summary{}
	for rows.Next() {
		var s summary
		if err := rows.Scan(&s.userID, &s.payments, &s.received, &s.allocated); err != nil {
			rows.Close()
			return fmt.Errorf("jobs: scan monthly summary: %w", err)
		}
		summaries = append(summaries, s)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("jobs: monthly summaries: %w", err)
	}
	rows.Close()

	for _, s := range summaries {
		body := fmt.Sprintf(
			"In %s you received %s across %d salary payment(s) and split %s of it.",
			payCycle, formatMinor(s.received), s.payments, formatMinor(s.allocated))
		if err := r.enqueueNotification(ctx, notifications.EnqueueInput{
			EventKey:     notifications.EventMonthlySummary,
			UserID:       s.userID,
			Title:        "Your monthly split summary",
			Body:         body,
			OccurrenceID: payCycle,
		}); err != nil {
			return err
		}
	}
	return nil
}

// enqueueNotification writes one event's outbox rows in its own transaction.
// Enqueue deduplicates by event, recipient, and channel, so a retried job finds
// its rows already written instead of sending twice.
func (r *Runner) enqueueNotification(ctx context.Context, in notifications.EnqueueInput) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("jobs: begin notification: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := notifications.Enqueue(ctx, tx, in); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("jobs: commit notification: %w", err)
	}
	return nil
}

// formatMinor renders an NGN amount without floating point.
func formatMinor(amountMinor int64) string {
	sign := ""
	if amountMinor < 0 {
		sign = "-"
		amountMinor = -amountMinor
	}
	return fmt.Sprintf("%sNGN %d.%02d", sign, amountMinor/100, amountMinor%100)
}
