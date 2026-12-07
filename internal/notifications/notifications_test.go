// Package notifications_test verifies the transactional outbox through its
// public interface: the event matrix writes notification rows in the
// caller's transaction, deduplicates by event, recipient, and channel,
// respects preferences for optional alerts, and delivers email without
// duplicating (issue 15, spec §13).
package notifications_test

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/notifications"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider/fake"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

const userID = "u_ada"

func newFixture(t *testing.T) (*notifications.Store, *pgxpool.Pool, *fake.Email) {
	t.Helper()
	pool, _ := testutil.Postgres(t)
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO users (id, first_name, last_name, email, password_hash)
		 VALUES ($1, 'Ada', 'L', 'ada@example.com', 'hash')`, userID); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	return notifications.NewStore(pool), pool, fake.NewEmail()
}

func enqueue(t *testing.T, pool *pgxpool.Pool, eventKey, userID string) {
	t.Helper()
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if err := notifications.Enqueue(t.Context(), tx, notifications.EnqueueInput{
		EventKey: eventKey,
		UserID:   userID,
		Title:    "A business event",
		Body:     "Something happened.",
	}); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatalf("commit: %v", err)
	}
}

func countRows(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var count int
	if err := pool.QueryRow(t.Context(), query, args...).Scan(&count); err != nil {
		t.Fatalf("count: %v", err)
	}
	return count
}

// TestEnqueueWritesTheMatrixChannels covers the event matrix (spec §13):
// salary received goes to email and in-app as an optional alert; the in-app
// row is delivered by existing, the email row waits for the worker.
func TestEnqueueWritesTheMatrixChannels(t *testing.T) {
	store, pool, _ := newFixture(t)
	enqueue(t, pool, notifications.EventSalaryReceived, userID)

	email := countRows(t, pool,
		`SELECT count(*) FROM notifications WHERE user_id = $1 AND event_key = $2 AND channel = 'email'`,
		userID, notifications.EventSalaryReceived)
	inApp := countRows(t, pool,
		`SELECT count(*) FROM notifications WHERE user_id = $1 AND event_key = $2 AND channel = 'in_app'`,
		userID, notifications.EventSalaryReceived)
	if email != 1 || inApp != 1 {
		t.Fatalf("email/in-app rows = %d/%d, want 1/1", email, inApp)
	}

	var class, status string
	if err := pool.QueryRow(t.Context(),
		`SELECT class, status FROM notifications WHERE user_id = $1 AND event_key = $2 AND channel = 'email'`,
		userID, notifications.EventSalaryReceived).Scan(&class, &status); err != nil {
		t.Fatalf("read email row: %v", err)
	}
	if class != "optional" {
		t.Errorf("class = %q, want optional", class)
	}
	if status != "pending" {
		t.Errorf("email status = %q, want pending", status)
	}

	// A security alert is mandatory and in-app only (story 97).
	enqueue(t, pool, notifications.EventSecurityAlert, userID)
	securityEmail := countRows(t, pool,
		`SELECT count(*) FROM notifications WHERE user_id = $1 AND event_key = 'security_alert' AND channel = 'email'`,
		userID)
	if securityEmail != 0 {
		t.Errorf("security alert email rows = %d, want 0", securityEmail)
	}
	var securityClass string
	if err := pool.QueryRow(t.Context(),
		`SELECT class FROM notifications WHERE user_id = $1 AND event_key = 'security_alert'`,
		userID).Scan(&securityClass); err != nil {
		t.Fatalf("read security row: %v", err)
	}
	if securityClass != "mandatory" {
		t.Errorf("security class = %q, want mandatory", securityClass)
	}
	_ = store
}

// TestMatrixCoversEveryEvent walks the whole spec §13 matrix: every event
// writes exactly the channels its row names, with the row's class.
func TestMatrixCoversEveryEvent(t *testing.T) {
	_, pool, _ := newFixture(t)

	for key, event := range notifications.Matrix {
		enqueue(t, pool, key, userID)

		var email, inApp int
		var emailClass, inAppClass string
		if err := pool.QueryRow(t.Context(),
			`SELECT count(*) FILTER (WHERE channel = 'email'),
			        count(*) FILTER (WHERE channel = 'in_app'),
			        coalesce(min(class) FILTER (WHERE channel = 'email'), ''),
			        coalesce(min(class) FILTER (WHERE channel = 'in_app'), '')
			 FROM notifications WHERE user_id = $1 AND type = $2`,
			userID, key).Scan(&email, &inApp, &emailClass, &inAppClass); err != nil {
			t.Fatalf("%s: read rows: %v", key, err)
		}

		wantEmail, wantInApp := 0, 0
		if event.Email {
			wantEmail = 1
		}
		if event.InApp {
			wantInApp = 1
		}
		if email != wantEmail || inApp != wantInApp {
			t.Errorf("%s: email/in-app rows = %d/%d, want %d/%d", key, email, inApp, wantEmail, wantInApp)
		}
		wantClass := notifications.ClassOptional
		if event.Mandatory {
			wantClass = notifications.ClassMandatory
		}
		if emailClass != "" && emailClass != wantClass {
			t.Errorf("%s: email class = %q, want %q", key, emailClass, wantClass)
		}
		if inAppClass != "" && inAppClass != wantClass {
			t.Errorf("%s: in-app class = %q, want %q", key, inAppClass, wantClass)
		}
	}
}

// TestEnqueueRollsBackWithTheBusinessEvent covers the outbox's core promise:
// a business transaction that rolls back leaves no notification behind.
func TestEnqueueRollsBackWithTheBusinessEvent(t *testing.T) {
	_, pool, _ := newFixture(t)

	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if err := notifications.Enqueue(t.Context(), tx, notifications.EnqueueInput{
		EventKey: notifications.EventSalaryReceived, UserID: userID,
	}); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatalf("rollback: %v", err)
	}

	if rows := countRows(t, pool, `SELECT count(*) FROM notifications WHERE user_id = $1`, userID); rows != 0 {
		t.Errorf("rows after rollback = %d, want 0", rows)
	}
}

// TestEnqueueDedupesByEventRecipientChannel covers story 98: a business event
// retried after a crash finds its rows already written and does not spam.
func TestEnqueueDedupesByEventRecipientChannel(t *testing.T) {
	_, pool, _ := newFixture(t)
	enqueue(t, pool, notifications.EventSalaryReceived, userID)
	enqueue(t, pool, notifications.EventSalaryReceived, userID)

	total := countRows(t, pool,
		`SELECT count(*) FROM notifications WHERE user_id = $1 AND event_key = 'salary_received'`, userID)
	if total != 2 {
		t.Errorf("rows = %d, want 2 (one per channel, not per attempt)", total)
	}
}

// TestEnqueueRespectsPreferences covers story 97: a muted optional alert
// writes nothing; a mandatory notice ignores the preference and still writes.
func TestEnqueueRespectsPreferences(t *testing.T) {
	store, pool, _ := newFixture(t)

	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if err := store.SetPreference(t.Context(), tx, userID, notifications.EventSalaryReceived, true); err != nil {
		t.Fatalf("SetPreference() error = %v", err)
	}
	// Muting a mandatory notice is refused (story 97).
	if err := store.SetPreference(t.Context(), tx, userID, notifications.EventTransferFailed, true); !errors.Is(err, notifications.ErrMandatoryImmutable) {
		t.Fatalf("SetPreference() on a mandatory event error = %v, want ErrMandatoryImmutable", err)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatalf("commit: %v", err)
	}

	enqueue(t, pool, notifications.EventSalaryReceived, userID)
	muted := countRows(t, pool,
		`SELECT count(*) FROM notifications WHERE user_id = $1 AND event_key = 'salary_received'`, userID)
	if muted != 0 {
		t.Errorf("muted optional alert wrote %d rows, want 0", muted)
	}

	enqueue(t, pool, notifications.EventTransferFailed, userID)
	mandatory := countRows(t, pool,
		`SELECT count(*) FROM notifications WHERE user_id = $1 AND event_key = 'transfer_failed'`, userID)
	if mandatory != 2 {
		t.Errorf("mandatory notice wrote %d rows, want 2 (email + in-app)", mandatory)
	}
}

// TestEnqueueRejectsUnknownEvent keeps the matrix honest: a caller cannot
// invent an event key that no matrix row describes.
func TestEnqueueRejectsUnknownEvent(t *testing.T) {
	_, pool, _ := newFixture(t)
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	err = notifications.Enqueue(t.Context(), tx, notifications.EnqueueInput{
		EventKey: "not_in_the_matrix", UserID: userID,
	})
	if err == nil {
		t.Fatal("Enqueue() with an unknown event key = nil, want an error")
	}
}

// TestDeliverDueSendsPendingEmail covers the worker (spec §13): pending email
// rows are sent through the provider with an idempotency key and marked sent.
func TestDeliverDueSendsPendingEmail(t *testing.T) {
	_, pool, email := newFixture(t)
	enqueue(t, pool, notifications.EventSalaryReceived, userID)

	dispatcher := notifications.NewDispatcher(pool, email)
	now := time.Now()
	sent, err := dispatcher.DeliverDue(t.Context(), now, 10)
	if err != nil {
		t.Fatalf("DeliverDue() error = %v", err)
	}
	if sent != 1 {
		t.Fatalf("sent = %d, want 1", sent)
	}
	if len(email.Sent) != 1 {
		t.Fatalf("provider received %d messages, want 1", len(email.Sent))
	}
	if email.Sent[0].To != "ada@example.com" {
		t.Errorf("recipient = %q, want ada@example.com", email.Sent[0].To)
	}
	if email.Sent[0].IdempotencyKey == "" {
		t.Error("email carries no idempotency key")
	}

	status := ""
	if err := pool.QueryRow(t.Context(),
		`SELECT status FROM notifications WHERE user_id = $1 AND event_key = 'salary_received' AND channel = 'email'`,
		userID).Scan(&status); err != nil {
		t.Fatalf("read status: %v", err)
	}
	if status != "sent" {
		t.Errorf("status = %q, want sent", status)
	}
}

// TestFailedDeliveryRetriesWithoutDuplicating covers the ticket bullet: a
// failed send is retried on the same row — never a second notification.
func TestFailedDeliveryRetriesWithoutDuplicating(t *testing.T) {
	_, pool, email := newFixture(t)
	enqueue(t, pool, notifications.EventSalaryReceived, userID)
	email.Failures = 1

	dispatcher := notifications.NewDispatcher(pool, email)
	now := time.Now()
	if _, err := dispatcher.DeliverDue(t.Context(), now, 10); err != nil {
		t.Fatalf("DeliverDue() error = %v", err)
	}

	var attempts int
	var nextAttempt *time.Time
	if err := pool.QueryRow(t.Context(),
		`SELECT attempts, next_attempt_at FROM notifications
		 WHERE user_id = $1 AND event_key = 'salary_received' AND channel = 'email'`,
		userID).Scan(&attempts, &nextAttempt); err != nil {
		t.Fatalf("read row: %v", err)
	}
	if attempts != 1 {
		t.Errorf("attempts = %d, want 1", attempts)
	}
	if nextAttempt == nil || !nextAttempt.After(now) {
		t.Errorf("next_attempt_at = %v, want a future backoff", nextAttempt)
	}

	// The row is not due yet: a second sweep at the same moment sends nothing.
	if sent, err := dispatcher.DeliverDue(t.Context(), now, 10); err != nil {
		t.Fatalf("DeliverDue() error = %v", err)
	} else if sent != 0 {
		t.Errorf("second sweep sent %d, want 0 (row is in backoff)", sent)
	}

	// Once due again, the same row is retried and finally sent.
	later := now.Add(time.Hour)
	if sent, err := dispatcher.DeliverDue(t.Context(), later, 10); err != nil {
		t.Fatalf("DeliverDue() error = %v", err)
	} else if sent != 1 {
		t.Errorf("retry sweep sent %d, want 1", sent)
	}
	rows := countRows(t, pool,
		`SELECT count(*) FROM notifications WHERE user_id = $1 AND event_key = 'salary_received'`, userID)
	if rows != 2 {
		t.Errorf("rows = %d, want 2 (no duplicate notification)", rows)
	}
}

// TestDeliverDueGivesUpAfterMaxAttempts moves a permanently failing email to
// the dead state instead of retrying forever (spec §15: bounded attempts).
func TestDeliverDueGivesUpAfterMaxAttempts(t *testing.T) {
	_, pool, email := newFixture(t)
	enqueue(t, pool, notifications.EventSalaryReceived, userID)
	email.Failures = 100

	dispatcher := notifications.NewDispatcher(pool, email)
	now := time.Now()
	for i := 0; i < notifications.MaxAttempts; i++ {
		if _, err := dispatcher.DeliverDue(t.Context(), now.Add(time.Duration(i)*time.Hour), 10); err != nil {
			t.Fatalf("DeliverDue() error = %v", err)
		}
	}
	var status string
	var attempts int
	if err := pool.QueryRow(t.Context(),
		`SELECT status, attempts FROM notifications
		 WHERE user_id = $1 AND event_key = 'salary_received' AND channel = 'email'`,
		userID).Scan(&status, &attempts); err != nil {
		t.Fatalf("read row: %v", err)
	}
	if status != "dead" {
		t.Errorf("status = %q after %d attempts, want dead", status, attempts)
	}
}

// TestEnqueueDedupesPerOccurrence covers story 98 in both directions: a
// retried business event finds its rows already written, while a second
// occurrence of the same event still notifies.
func TestEnqueueDedupesPerOccurrence(t *testing.T) {
	_, pool, _ := newFixture(t)

	enqueueWith := func(occurrence string) {
		t.Helper()
		tx, err := pool.Begin(t.Context())
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		defer func() { _ = tx.Rollback(t.Context()) }()
		if err := notifications.Enqueue(t.Context(), tx, notifications.EnqueueInput{
			EventKey: notifications.EventSalaryReceived, UserID: userID,
			Title: "Salary received", Body: "Your salary arrived.",
			OccurrenceID: occurrence,
		}); err != nil {
			t.Fatalf("Enqueue() error = %v", err)
		}
		if err := tx.Commit(t.Context()); err != nil {
			t.Fatalf("commit: %v", err)
		}
	}
	enqueueWith("sp_jan")
	enqueueWith("sp_jan") // the same event retried: no new rows
	enqueueWith("sp_feb") // a second occurrence: new rows

	total := countRows(t, pool,
		`SELECT count(*) FROM notifications WHERE user_id = $1 AND type = 'salary_received'`, userID)
	if total != 4 {
		t.Errorf("rows = %d, want 4 (two occurrences x two channels)", total)
	}
}
