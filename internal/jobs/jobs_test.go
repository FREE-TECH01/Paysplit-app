package jobs_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/jobs"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

var lagos = time.FixedZone("Africa/Lagos", 60*60)

func newTestRunner(t *testing.T) (*jobs.Runner, *pgxpool.Pool) {
	t.Helper()
	pool, _ := testutil.Postgres(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return jobs.New(pool, logger, jobs.Deps{}), pool
}

func scheduledFor(due []jobs.Scheduled, kind jobs.Kind) (jobs.Scheduled, bool) {
	for _, s := range due {
		if s.Kind == kind {
			return s, true
		}
	}
	return jobs.Scheduled{}, false
}

func TestDueSchedulesFollowTheSpecifiedIntervals(t *testing.T) {
	morning := time.Date(2026, 12, 7, 7, 30, 0, 0, lagos)
	due := jobs.DueSchedules(morning)

	for _, kind := range []jobs.Kind{
		jobs.KindTransferRetry,
		jobs.KindTransferReconcile,
		jobs.KindDVAReconcile,
		jobs.KindSalaryProvisionRetry,
		jobs.KindOutboxDispatch,
		jobs.KindMonthlySummary,
		jobs.KindSessionCleanup,
		jobs.KindIdempotencyCleanup,
	} {
		if _, ok := scheduledFor(due, kind); !ok {
			t.Errorf("DueSchedules(07:30 Lagos) does not include %s", kind)
		}
	}
	if _, ok := scheduledFor(due, jobs.KindPaydayReminder); ok {
		t.Error("payday reminder is due before 08:00 Africa/Lagos")
	}

	payday := time.Date(2026, 12, 7, 8, 0, 0, 0, lagos)
	if _, ok := scheduledFor(jobs.DueSchedules(payday), jobs.KindPaydayReminder); !ok {
		t.Error("payday reminder is not due at 08:00 Africa/Lagos")
	}

	// The five-minute and fifteen-minute sweeps share a window inside the same
	// bucket, and roll over when the bucket does.
	first, _ := scheduledFor(jobs.DueSchedules(morning), jobs.KindTransferReconcile)
	next, _ := scheduledFor(jobs.DueSchedules(morning.Add(2*time.Minute)), jobs.KindTransferReconcile)
	if first.DedupeKey != next.DedupeKey {
		t.Errorf("reconcile window changed within five minutes: %q then %q", first.DedupeKey, next.DedupeKey)
	}
	rolled, _ := scheduledFor(jobs.DueSchedules(morning.Add(5*time.Minute)), jobs.KindTransferReconcile)
	if rolled.DedupeKey == first.DedupeKey {
		t.Error("reconcile window did not roll over after five minutes")
	}

	// The monthly summary covers the previous month.
	summary, _ := scheduledFor(due, jobs.KindMonthlySummary)
	if summary.DedupeKey != "2026-11" {
		t.Errorf("monthly summary window = %q, want 2026-11", summary.DedupeKey)
	}
}

func TestEnqueueDeduplicatesAWindow(t *testing.T) {
	runner, pool := newTestRunner(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

	first, err := runner.Enqueue(ctx, jobs.KindTransferRetry, "2026-12-07T10:00", now)
	if err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	second, err := runner.Enqueue(ctx, jobs.KindTransferRetry, "2026-12-07T10:00", now)
	if err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	if !first || second {
		t.Fatalf("Enqueue() inserted = %v then %v, want true then false", first, second)
	}

	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jobs`).Scan(&count); err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if count != 1 {
		t.Fatalf("job count = %d, want 1", count)
	}
}

func TestRunDueExecutesAndCompletesARegisteredHandler(t *testing.T) {
	runner, _ := newTestRunner(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

	var ran int
	runner.Register("test_job", func(_ context.Context, job jobs.Job) error {
		ran++
		if job.Kind != "test_job" {
			t.Errorf("handler received kind %q", job.Kind)
		}
		return nil
	})
	if _, err := runner.Enqueue(ctx, "test_job", "", now); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}

	summary, err := runner.RunDue(ctx, now, 10)
	if err != nil {
		t.Fatalf("RunDue() error = %v", err)
	}
	if summary.Claimed != 1 || summary.Succeeded != 1 {
		t.Fatalf("summary = %+v, want 1 claimed and 1 succeeded", summary)
	}
	if ran != 1 {
		t.Fatalf("handler ran %d times, want 1", ran)
	}

	var status string
	var attempts int
	var completedAt *time.Time
	if err := runnerPool(t, runner).QueryRow(ctx,
		`SELECT status, attempts, completed_at FROM jobs`).Scan(&status, &attempts, &completedAt); err != nil {
		t.Fatalf("read job: %v", err)
	}
	if status != jobs.StatusDone {
		t.Errorf("status = %q, want %q", status, jobs.StatusDone)
	}
	if attempts != 1 {
		t.Errorf("attempts = %d, want 1", attempts)
	}
	if completedAt == nil {
		t.Error("completed_at is NULL, want the completion time")
	}

	again, err := runner.RunDue(ctx, now, 10)
	if err != nil {
		t.Fatalf("second RunDue() error = %v", err)
	}
	if again.Claimed != 0 || ran != 1 {
		t.Fatalf("completed job ran again: summary = %+v, handler calls = %d", again, ran)
	}
}

func TestFailedJobBacksOffAndReachesDeadLetter(t *testing.T) {
	runner, pool := newTestRunner(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

	runner.Register("always_fails", func(context.Context, jobs.Job) error {
		return errors.New("boom")
	})
	if _, err := runner.Enqueue(ctx, "always_fails", "", now); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE jobs SET max_attempts = 2`); err != nil {
		t.Fatalf("set max attempts: %v", err)
	}

	first, err := runner.RunDue(ctx, now, 10)
	if err != nil {
		t.Fatalf("first RunDue() error = %v", err)
	}
	if first.Failed != 1 {
		t.Fatalf("summary = %+v, want 1 failed", first)
	}
	job, err := runner.Get(ctx, onlyJobID(t, pool))
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if job.Status != jobs.StatusPending {
		t.Errorf("status after first failure = %q, want pending", job.Status)
	}
	if job.Attempts != 1 {
		t.Errorf("attempts = %d, want 1", job.Attempts)
	}
	if !job.RunAt.After(now) {
		t.Errorf("run_at = %v, want a backed-off time after %v", job.RunAt, now)
	}

	// Not due again until the backoff elapses.
	early, err := runner.RunDue(ctx, now.Add(10*time.Second), 10)
	if err != nil {
		t.Fatalf("early RunDue() error = %v", err)
	}
	if early.Claimed != 0 {
		t.Fatalf("job ran before its backoff: %+v", early)
	}

	second, err := runner.RunDue(ctx, now.Add(time.Minute), 10)
	if err != nil {
		t.Fatalf("second RunDue() error = %v", err)
	}
	if second.Dead != 1 {
		t.Fatalf("summary = %+v, want 1 dead", second)
	}
	job, err = runner.Get(ctx, onlyJobID(t, pool))
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if job.Status != jobs.StatusDead {
		t.Errorf("status = %q, want dead", job.Status)
	}
	if job.LastError == "" {
		t.Error("last_error is empty, want the failure recorded")
	}

	later, err := runner.RunDue(ctx, now.Add(24*time.Hour), 10)
	if err != nil {
		t.Fatalf("later RunDue() error = %v", err)
	}
	if later.Claimed != 0 {
		t.Fatalf("dead job was claimed again: %+v", later)
	}
}

func TestRunDueReclaimsAStaleRunningJobAfterAWorkerRestart(t *testing.T) {
	runner, pool := newTestRunner(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

	var ran int
	runner.Register("test_job", func(context.Context, jobs.Job) error {
		ran++
		return nil
	})
	if _, err := runner.Enqueue(ctx, "test_job", "", now); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	// A worker claimed the job and died before finishing it.
	if _, err := pool.Exec(ctx,
		`UPDATE jobs SET status = 'running', locked_at = $1, locked_by = 'dead-worker', attempts = 1`,
		now.Add(-time.Hour)); err != nil {
		t.Fatalf("simulate abandoned claim: %v", err)
	}

	summary, err := runner.RunDue(ctx, now, 10)
	if err != nil {
		t.Fatalf("RunDue() error = %v", err)
	}
	if summary.Claimed != 1 || ran != 1 {
		t.Fatalf("stale job was not reclaimed: summary = %+v, handler calls = %d", summary, ran)
	}
}

func TestTickSchedulesEachWindowOnceAndIsIdempotent(t *testing.T) {
	runner, _ := newTestRunner(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, lagos)

	var ran int
	runner.Register(jobs.KindTransferRetry, func(context.Context, jobs.Job) error {
		ran++
		return nil
	})

	first, err := runner.Tick(ctx, now)
	if err != nil {
		t.Fatalf("Tick() error = %v", err)
	}
	if first.Scheduled < 1 {
		t.Errorf("scheduled = %d, want at least the registered kind", first.Scheduled)
	}
	if !first.Leader {
		t.Error("Leader = false, want the tick to hold scheduler leadership")
	}
	if ran != 1 {
		t.Fatalf("handler ran %d times, want 1", ran)
	}

	second, err := runner.Tick(ctx, now)
	if err != nil {
		t.Fatalf("second Tick() error = %v", err)
	}
	if second.Scheduled != 0 || second.Claimed != 0 {
		t.Errorf("second Tick() = %+v, want no new work", second)
	}
	if ran != 1 {
		t.Errorf("handler ran %d times after a repeated tick, want 1", ran)
	}
}

func TestConcurrentTicksRunScheduledWorkOnce(t *testing.T) {
	runner, _ := newTestRunner(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, lagos)

	var ran int
	runner.Register(jobs.KindTransferRetry, func(context.Context, jobs.Job) error {
		ran++
		return nil
	})

	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			_, err := runner.Tick(ctx, now)
			results <- err
		}()
	}
	for i := 0; i < 2; i++ {
		if err := <-results; err != nil {
			t.Fatalf("Tick() error = %v", err)
		}
	}
	if ran != 1 {
		t.Fatalf("handler ran %d times under concurrent ticks, want 1", ran)
	}
}

func TestPaydayReminderNotifiesUsersExpectingSalaryTomorrow(t *testing.T) {
	runner, pool := newTestRunner(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 8, 0, 0, 0, lagos)

	userID := insertUser(t, pool, "reminder@example.com")
	if _, err := pool.Exec(ctx,
		`INSERT INTO salary_accounts (user_id, status, expected_salary_day) VALUES ($1, 'active', $2)`,
		userID, 8); err != nil {
		t.Fatalf("insert salary account: %v", err)
	}

	if _, err := runner.Enqueue(ctx, jobs.KindPaydayReminder, "2026-12-07", now); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	summary, err := runner.RunDue(ctx, now, 10)
	if err != nil {
		t.Fatalf("RunDue() error = %v", err)
	}
	if summary.Failed > 0 {
		t.Fatalf("reminder job failed: %s", lastJobError(t, pool))
	}

	var count int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM notifications WHERE user_id = $1 AND event_key LIKE $2`,
		userID, "upcoming_split_reminder%").Scan(&count); err != nil {
		t.Fatalf("count notifications: %v", err)
	}
	if count != 1 {
		t.Fatalf("reminder rows = %d, want 1", count)
	}
}

func TestMonthlySummaryCoversThePreviousMonth(t *testing.T) {
	runner, pool := newTestRunner(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 0, 5, 0, 0, lagos)

	userID := insertUser(t, pool, "summary@example.com")
	if _, err := pool.Exec(ctx,
		`INSERT INTO salary_payments
		 (id, user_id, provider, provider_reference, pay_cycle, amount_minor,
		  allocated_minor, remaining_minor, occurred_at)
		 VALUES ('sp_summary', $1, 'paystack', 'ref_summary', '2026-11', 100000, 40000, 60000, now())`,
		userID); err != nil {
		t.Fatalf("insert salary payment: %v", err)
	}

	if _, err := runner.Enqueue(ctx, jobs.KindMonthlySummary, "2026-11", now); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	summary, err := runner.RunDue(ctx, now, 10)
	if err != nil {
		t.Fatalf("RunDue() error = %v", err)
	}
	if summary.Failed > 0 {
		t.Fatalf("summary job failed: %s", lastJobError(t, pool))
	}

	var body string
	if err := pool.QueryRow(ctx,
		`SELECT body FROM notifications
		 WHERE user_id = $1 AND event_key = 'monthly_split_summary:2026-11' AND channel = 'in_app'`,
		userID).Scan(&body); err != nil {
		t.Fatalf("read summary notification: %v", err)
	}
	if body == "" {
		t.Fatal("summary body is empty")
	}
}

func lastJobError(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var kind, lastError string
	if err := pool.QueryRow(context.Background(),
		`SELECT kind, last_error FROM jobs ORDER BY created_at DESC LIMIT 1`).Scan(&kind, &lastError); err != nil {
		return err.Error()
	}
	return kind + ": " + lastError
}

func onlyJobID(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var id string
	if err := pool.QueryRow(context.Background(), `SELECT id FROM jobs LIMIT 1`).Scan(&id); err != nil {
		t.Fatalf("read job id: %v", err)
	}
	return id
}

func runnerPool(t *testing.T, runner *jobs.Runner) *pgxpool.Pool {
	t.Helper()
	return runner.Pool()
}

func insertUser(t *testing.T, pool *pgxpool.Pool, email string) string {
	t.Helper()
	userID := "usr_" + email
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO users (id, first_name, last_name, email, password_hash)
		 VALUES ($1, 'Test', 'User', $2, 'hash')`, userID, email); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	return userID
}
