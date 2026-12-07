package notifications

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
)

// MaxAttempts is the bounded retry budget of one email (spec §15: bounded
// attempts). A row that exhausts it moves to the dead state for a human.
const MaxAttempts = 5

// inFlightGuard parks a claimed row long enough that a second worker does not
// pick it up mid-send; a crash mid-send recovers when the guard expires.
const inFlightGuard = 5 * time.Minute

// backoff is the wait before retry n, counted from one.
var backoff = []time.Duration{
	time.Minute,
	5 * time.Minute,
	15 * time.Minute,
	time.Hour,
}

// Dispatcher delivers the email channel of the outbox (spec §13: a worker
// sends pending notifications with an idempotency key). It is the unit of
// work the scheduler drives continuously (spec §15).
type Dispatcher struct {
	pool  *pgxpool.Pool
	email provider.EmailProvider
}

// NewDispatcher builds a Dispatcher over a pool and an email provider.
func NewDispatcher(pool *pgxpool.Pool, email provider.EmailProvider) *Dispatcher {
	return &Dispatcher{pool: pool, email: email}
}

// pendingEmail is one claimed row on its way to the provider.
type pendingEmail struct {
	id      string
	to      string
	subject string
	body    string
}

// DeliverDue claims the due email rows with FOR UPDATE SKIP LOCKED and sends
// them, so two workers never send the same notification. It returns the
// number of rows it sent successfully.
//
// A claim bumps the attempt counter and parks the row before the send: a
// crash mid-send leaves a row that recovers after the guard, and the
// provider's idempotency key keeps a redelivered send from reaching the
// recipient twice. A failed send retries on the same row — never as a second
// notification — until MaxAttempts, after which it is dead.
func (d *Dispatcher) DeliverDue(ctx context.Context, now time.Time, limit int) (int, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	pending, err := d.claimDue(ctx, now, limit)
	if err != nil {
		return 0, err
	}

	sent := 0
	for _, email := range pending {
		err := d.email.SendEmail(ctx, provider.EmailMessage{
			To:             email.to,
			Subject:        email.subject,
			Body:           email.body,
			IdempotencyKey: email.id,
		})
		if err == nil {
			if _, updateErr := d.pool.Exec(ctx,
				`UPDATE notifications SET status = $2, sent_at = now(), next_attempt_at = NULL WHERE id = $1`,
				email.id, StatusSent); updateErr != nil {
				return sent, fmt.Errorf("notifications: mark sent: %w", updateErr)
			}
			sent++
			continue
		}
		if retryErr := d.recordFailure(ctx, email.id, now); retryErr != nil {
			return sent, retryErr
		}
	}
	return sent, nil
}

// claimDue takes the due email rows and parks them before the sends, so a
// second worker cannot pick up the same notification.
func (d *Dispatcher) claimDue(ctx context.Context, now time.Time, limit int) ([]pendingEmail, error) {
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("notifications: begin claim: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx,
		`WITH due AS (
			SELECT id FROM notifications
			WHERE channel = $2 AND status = $3
			  AND (next_attempt_at IS NULL OR next_attempt_at <= $1)
			ORDER BY created_at, id
			FOR UPDATE SKIP LOCKED
			LIMIT $4
		)
		UPDATE notifications n
		SET attempts = attempts + 1, next_attempt_at = $1 + $5
		FROM due WHERE n.id = due.id
		RETURNING n.id, n.user_id, n.title, n.body`,
		now, ChannelEmail, StatusPending, limit, inFlightGuard)
	if err != nil {
		return nil, fmt.Errorf("notifications: claim due emails: %w", err)
	}
	defer rows.Close()

	type claimedRow struct {
		id     string
		userID string
		email  pendingEmail
	}
	claimedRows := []claimedRow{}
	for rows.Next() {
		var row claimedRow
		if err := rows.Scan(&row.id, &row.userID, &row.email.subject, &row.email.body); err != nil {
			rows.Close()
			return nil, fmt.Errorf("notifications: scan claim: %w", err)
		}
		row.email.id = row.id
		claimedRows = append(claimedRows, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("notifications: claim due emails: %w", err)
	}
	rows.Close()
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("notifications: commit claim: %w", err)
	}

	// The recipient's address comes from the users table: the outbox stores
	// the recipient by reference, never a copy of the address.
	claimed := make([]pendingEmail, 0, len(claimedRows))
	for _, row := range claimedRows {
		if err := d.pool.QueryRow(ctx,
			`SELECT email FROM users WHERE id = $1`, row.userID).Scan(&row.email.to); err != nil {
			return nil, fmt.Errorf("notifications: recipient: %w", err)
		}
		claimed = append(claimed, row.email)
	}
	return claimed, nil
}

// recordFailure backs a failed send off, or moves it to dead once its retry
// budget is spent (spec §15: bounded attempts, dead-letter state).
func (d *Dispatcher) recordFailure(ctx context.Context, notificationID string, now time.Time) error {
	var attempts int
	if err := d.pool.QueryRow(ctx,
		`SELECT attempts FROM notifications WHERE id = $1`, notificationID).Scan(&attempts); err != nil {
		return fmt.Errorf("notifications: read attempts: %w", err)
	}
	if attempts >= MaxAttempts {
		if _, err := d.pool.Exec(ctx,
			`UPDATE notifications SET status = $2, next_attempt_at = NULL WHERE id = $1`,
			notificationID, StatusDead); err != nil {
			return fmt.Errorf("notifications: dead-letter: %w", err)
		}
		return nil
	}
	delay := backoff[len(backoff)-1]
	if attempts-1 >= 0 && attempts-1 < len(backoff) {
		delay = backoff[attempts-1]
	}
	if _, err := d.pool.Exec(ctx,
		`UPDATE notifications SET next_attempt_at = $2 WHERE id = $1`,
		notificationID, now.Add(delay)); err != nil {
		return fmt.Errorf("notifications: schedule retry: %w", err)
	}
	return nil
}
