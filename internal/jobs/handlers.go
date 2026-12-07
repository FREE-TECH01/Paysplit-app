package jobs

import (
	"context"
	"errors"
	"fmt"

	"github.com/FREE-TECH01/Paysplit-app/internal/admin"
	"github.com/FREE-TECH01/Paysplit-app/internal/auth"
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
	payCycle := job.RunAt.In(lagos).AddDate(0, -1, 0).Format("2006-01")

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
