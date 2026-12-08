package jobs_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/jobs"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider/fake"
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
	// The 1st is the one day every recurring window is due, so the interval
	// rules can be checked against it without a window being accidentally
	// silent for its own reason.
	morning := time.Date(2026, 12, 1, 7, 30, 0, 0, lagos)
	due := jobs.DueSchedules(morning)

	for _, kind := range []jobs.Kind{
		jobs.KindTransferRetry,
		jobs.KindTransferReconcile,
		jobs.KindDVAReconcile,
		jobs.KindLedgerReconcile,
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

// The monthly summary is due for the whole month it summarizes, in
// Africa/Lagos, keyed by that month: a tick on the 1st fires it in normal
// operation, and a process that was down on the 1st still catches up later in
// the month instead of silently dropping the notification.
func TestMonthlySummaryIsDueForTheWholeMonthItSummarizes(t *testing.T) {
	first, ok := scheduledFor(jobs.DueSchedules(time.Date(2026, 12, 1, 0, 5, 0, 0, lagos)), jobs.KindMonthlySummary)
	if !ok {
		t.Fatal("monthly summary is not due on the 1st of the month")
	}
	if first.DedupeKey != "2026-11" {
		t.Errorf("monthly summary window = %q, want 2026-11", first.DedupeKey)
	}

	// Later in the same month the same window is still named, so a missed 1st
	// is recovered. The window is the month being summarized, never the day.
	for _, day := range []time.Time{
		time.Date(2026, 12, 2, 0, 5, 0, 0, lagos),
		time.Date(2026, 12, 2, 13, 30, 0, 0, lagos),
		time.Date(2026, 12, 15, 13, 0, 0, 0, lagos),
		time.Date(2026, 12, 31, 23, 59, 0, 0, lagos),
	} {
		later, ok := scheduledFor(jobs.DueSchedules(day), jobs.KindMonthlySummary)
		if !ok {
			t.Errorf("monthly summary is not due on %s, want a catch-up", day.In(lagos).Format(time.RFC3339))
			continue
		}
		if later.DedupeKey != "2026-11" {
			t.Errorf("monthly summary window on %s = %q, want 2026-11", day.In(lagos).Format(time.RFC3339), later.DedupeKey)
		}
	}

	// The month rolls over on the 1st in Lagos, opening a new window that names
	// the month just closed.
	january, ok := scheduledFor(jobs.DueSchedules(time.Date(2027, 1, 1, 6, 0, 0, 0, lagos)), jobs.KindMonthlySummary)
	if !ok {
		t.Fatal("monthly summary is not due on 1 January")
	}
	if january.DedupeKey != "2026-12" {
		t.Errorf("1 January window = %q, want 2026-12", january.DedupeKey)
	}

	// The month is a Lagos month, not a UTC one. The evening of the 30th UTC is
	// already December in Lagos and summarizes November; the evening of the 31st
	// UTC is already January in Lagos and summarizes December.
	lateOnTheThirtieth := time.Date(2026, 11, 30, 23, 30, 0, 0, time.UTC)
	november, ok := scheduledFor(jobs.DueSchedules(lateOnTheThirtieth), jobs.KindMonthlySummary)
	if !ok {
		t.Fatalf("%s is December in Lagos and is due", lateOnTheThirtieth)
	}
	if november.DedupeKey != "2026-11" {
		t.Errorf("%s window = %q, want 2026-11", lateOnTheThirtieth, november.DedupeKey)
	}
	lateOnTheThirtyFirst := time.Date(2026, 12, 31, 23, 30, 0, 0, time.UTC)
	december, ok := scheduledFor(jobs.DueSchedules(lateOnTheThirtyFirst), jobs.KindMonthlySummary)
	if !ok {
		t.Fatalf("%s is January in Lagos and is due", lateOnTheThirtyFirst)
	}
	if december.DedupeKey != "2026-12" {
		t.Errorf("%s window = %q, want 2026-12", lateOnTheThirtyFirst, december.DedupeKey)
	}
}

// The monthly summary is sent once per calendar month: a tick on the 1st sends
// it, and later ticks in the same month queue nothing new because the window
// they name has already been sent (issue 24).
func TestTickSendsTheMonthlySummaryOncePerMonth(t *testing.T) {
	runner, pool := newTestRunner(t)
	ctx := context.Background()

	var windows []string
	runner.Register(jobs.KindMonthlySummary, func(_ context.Context, job jobs.Job) error {
		windows = append(windows, job.DedupeKey)
		return nil
	})

	if _, err := runner.Tick(ctx, time.Date(2026, 12, 1, 9, 0, 0, 0, lagos)); err != nil {
		t.Fatalf("Tick() on the 1st error = %v", err)
	}
	if len(windows) != 1 || windows[0] != "2026-11" {
		t.Fatalf("monthly summary windows after the 1st = %v, want [2026-11]", windows)
	}

	// Later ticks in December name the same window, which has already been
	// sent, so they add neither work nor a queue row.
	for _, later := range []time.Time{
		time.Date(2026, 12, 2, 9, 0, 0, 0, lagos),
		time.Date(2026, 12, 15, 9, 0, 0, 0, lagos),
		time.Date(2026, 12, 31, 23, 0, 0, 0, lagos),
	} {
		if _, err := runner.Tick(ctx, later); err != nil {
			t.Fatalf("Tick() on %s error = %v", later.Format(time.RFC3339), err)
		}
	}
	if len(windows) != 1 {
		t.Errorf("monthly summary ran %d times in December, want 1", len(windows))
	}
	var queued int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind = $1`, jobs.KindMonthlySummary).Scan(&queued); err != nil {
		t.Fatalf("count summary jobs: %v", err)
	}
	if queued != 1 {
		t.Errorf("monthly summary queue rows after December = %d, want 1", queued)
	}

	// January closes December, so it is a window of its own.
	if _, err := runner.Tick(ctx, time.Date(2027, 1, 1, 9, 0, 0, 0, lagos)); err != nil {
		t.Fatalf("Tick() on 1 January error = %v", err)
	}
	if len(windows) != 2 || windows[1] != "2026-12" {
		t.Errorf("monthly summary windows after January = %v, want [2026-11 2026-12]", windows)
	}
}

// A process that was down on the 1st still sends last month's summary later in
// the month, rather than dropping a user-facing notification for good.
func TestTickCatchesUpAMonthlySummaryMissedOnTheFirst(t *testing.T) {
	runner, _ := newTestRunner(t)
	ctx := context.Background()

	var windows []string
	runner.Register(jobs.KindMonthlySummary, func(_ context.Context, job jobs.Job) error {
		windows = append(windows, job.DedupeKey)
		return nil
	})

	// The first tick of December happens on the 15th.
	if _, err := runner.Tick(ctx, time.Date(2026, 12, 15, 9, 0, 0, 0, lagos)); err != nil {
		t.Fatalf("Tick() on the 15th error = %v", err)
	}
	if len(windows) != 1 || windows[0] != "2026-11" {
		t.Fatalf("monthly summary windows after a late first tick = %v, want [2026-11]", windows)
	}
}

// The Ledger is reconciled against the payment provider once a day (spec §15),
// on the same daily window the other daily sweeps use (issue 24).
func TestLedgerReconciliationIsDueOncePerLocalDay(t *testing.T) {
	morning := time.Date(2026, 12, 8, 6, 30, 0, 0, lagos)
	first, ok := scheduledFor(jobs.DueSchedules(morning), jobs.KindLedgerReconcile)
	if !ok {
		t.Fatalf("DueSchedules(06:30 Lagos) does not include %s", jobs.KindLedgerReconcile)
	}
	if first.DedupeKey != "2026-12-08" {
		t.Errorf("ledger reconcile window = %q, want 2026-12-08", first.DedupeKey)
	}

	// Later the same day names the same window, so a repeated tick adds no work.
	sameDay, _ := scheduledFor(jobs.DueSchedules(morning.Add(9*time.Hour)), jobs.KindLedgerReconcile)
	if sameDay.DedupeKey != first.DedupeKey {
		t.Errorf("ledger reconcile window changed within the day: %q then %q", first.DedupeKey, sameDay.DedupeKey)
	}

	// The next local day opens a new window.
	nextDay, _ := scheduledFor(jobs.DueSchedules(morning.Add(24*time.Hour)), jobs.KindLedgerReconcile)
	if nextDay.DedupeKey != "2026-12-09" {
		t.Errorf("next-day ledger reconcile window = %q, want 2026-12-09", nextDay.DedupeKey)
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

// The monthly summary names the month it summarizes in both its dedupe key and
// the Pay Cycle it aggregates, and the two have to agree on every day of the
// year. Subtracting a month with AddDate(0, -1, 0) overflows into the current
// month whenever the previous month is shorter -- the 31st of March names
// March, not February -- so the summary would describe a partial current month
// under a key naming the previous one. These are the days that overflow, and
// the catch-up path a process that was down on the 1st lands on is exactly the
// path that hits them.
func TestMonthlySummaryNamesTheSameMonthOnEveryOverflowDay(t *testing.T) {
	// day is a tick in Africa/Lagos; want is the Pay Cycle it must summarize.
	tests := []struct {
		day  time.Time
		want string
	}{
		{time.Date(2026, 3, 29, 9, 0, 0, 0, lagos), "2026-02"},
		{time.Date(2026, 3, 31, 9, 0, 0, 0, lagos), "2026-02"},
		{time.Date(2026, 5, 31, 9, 0, 0, 0, lagos), "2026-04"},
		{time.Date(2026, 7, 31, 9, 0, 0, 0, lagos), "2026-06"},
		{time.Date(2026, 10, 31, 9, 0, 0, 0, lagos), "2026-09"},
		{time.Date(2026, 12, 31, 9, 0, 0, 0, lagos), "2026-11"},
		// The January boundary, where the previous month belongs to the
		// previous year.
		{time.Date(2027, 1, 31, 9, 0, 0, 0, lagos), "2026-12"},
	}

	for _, tt := range tests {
		t.Run(tt.day.Format("2006-01-02"), func(t *testing.T) {
			runner, pool := newTestRunner(t)
			ctx := context.Background()

			// The window the scheduler names is the window the handler must
			// send, so the test drives the job under the real key.
			window, due := scheduledFor(jobs.DueSchedules(tt.day), jobs.KindMonthlySummary)
			if !due {
				t.Fatalf("monthly summary is not due on %s", tt.day)
			}
			if window.DedupeKey != tt.want {
				t.Fatalf("scheduler window = %q, want %q", window.DedupeKey, tt.want)
			}

			userID := insertUser(t, pool, "overflow-"+tt.day.Format("0102")+"@example.com")
			if _, err := pool.Exec(ctx,
				`INSERT INTO salary_payments
				 (id, user_id, provider, provider_reference, pay_cycle, amount_minor,
				  allocated_minor, remaining_minor, occurred_at)
				 VALUES ('sp_overflow_' || $2, $1, 'paystack', 'ref_overflow_' || $2, $3,
				  250000, 100000, 150000, now())`,
				userID, tt.day.Format("0102"), tt.want); err != nil {
				t.Fatalf("insert salary payment: %v", err)
			}

			if _, err := runner.Enqueue(ctx, jobs.KindMonthlySummary, window.DedupeKey, tt.day); err != nil {
				t.Fatalf("Enqueue() error = %v", err)
			}
			summary, err := runner.RunDue(ctx, tt.day, 10)
			if err != nil {
				t.Fatalf("RunDue() error = %v", err)
			}
			if summary.Failed > 0 {
				t.Fatalf("summary job failed: %s", lastJobError(t, pool))
			}

			var body string
			if err := pool.QueryRow(ctx,
				`SELECT body FROM notifications
				 WHERE user_id = $1 AND event_key = $2 AND channel = 'in_app'`,
				userID, "monthly_split_summary:"+tt.want).Scan(&body); err != nil {
				t.Fatalf("no summary sent for %s under %q: %v", tt.day, tt.want, err)
			}
			if !strings.Contains(body, "In "+tt.want+" ") {
				t.Errorf("summary body %q does not describe Pay Cycle %s, the month the dedupe key names", body, tt.want)
			}
		})
	}
}

// newRunnerWith builds a Runner over the test schema with the supplied
// collaborators, so a test can supply just the dependency a handler needs.
func newRunnerWith(t *testing.T, pool *pgxpool.Pool, deps jobs.Deps) *jobs.Runner {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return jobs.New(pool, logger, deps)
}

// settleTransfer writes the Split Engine's records up to one Transfer the
// provider settled, so the daily Ledger reconciliation has a settled Transfer
// to compare against the provider's record of truth. It returns the Transfer's
// ID and the reference the provider knows it by.
func settleTransfer(t *testing.T, pool *pgxpool.Pool, slug string, amountMinor int64) (string, string) {
	t.Helper()
	ctx := context.Background()
	userID := insertUser(t, pool, slug+"@example.com")
	transferID := "tr_" + slug
	reference := "payplit-" + transferID

	stmts := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO beneficiaries
		   (id, user_id, name, bank_code, bank_name, account_number_enc,
		    account_number_masked, account_name, narration)
		 VALUES ($1, $2, 'Chidi', '001', 'Test Bank', decode('0102030405060708', 'hex'),
		 	'*****6789', 'CHIDI OKAFOR', 'Rent')`,
			[]any{"ben_" + slug, userID}},
		{`INSERT INTO salary_payments
		   (id, user_id, provider, provider_reference, pay_cycle, amount_minor,
		    allocated_minor, remaining_minor, occurred_at)
		 VALUES ($1, $2, 'paystack', $1, '2026-11', $3, $3, 0, now())`,
			[]any{"sp_" + slug, userID, amountMinor}},
		{`INSERT INTO split_executions
		   (id, salary_payment_id, user_id, trigger_kind, base_amount_minor, currency, status)
		 VALUES ($1, $2, $3, 'automatic', $4, 'NGN', 'successful')`,
			[]any{"se_" + slug, "sp_" + slug, userID, amountMinor}},
		{`INSERT INTO split_rules
		   (id, user_id, name, destination_type, destination_id, method, amount_minor, priority, status)
		 VALUES ($1, $2, 'Rent', 'beneficiary', $3, 'fixed', $4, 1, 'active')`,
			[]any{"sr_" + slug, userID, "ben_" + slug, amountMinor}},
		{`INSERT INTO split_allocations
		   (id, split_execution_id, split_rule_id, user_id, ordinal, rule_name,
		    destination_type, destination_id, method, fixed_minor, priority,
		    requested_amount_minor, allocated_amount_minor, status)
		 VALUES ($1, $2, $3, $4, 1, 'Rent', 'beneficiary', $5, 'fixed', $6, 1, $6, $6, 'success')`,
			[]any{"al_" + slug, "se_" + slug, "sr_" + slug, userID, "ben_" + slug, amountMinor}},
		{`INSERT INTO transfers
		   (id, allocation_id, user_id, beneficiary_id, salary_payment_id, amount_minor,
		    currency, status, provider_reference, campaign, initiated_at, settled_at)
		 VALUES ($1, $2, $3, $4, $5, $6, 'NGN', 'success', $7, 0, now(), now())`,
			[]any{transferID, "al_" + slug, userID, "ben_" + slug, "sp_" + slug, amountMinor, reference}},
	}
	for _, stmt := range stmts {
		if _, err := pool.Exec(ctx, stmt.sql, stmt.args...); err != nil {
			t.Fatalf("seed settled transfer %q: %v", slug, err)
		}
	}
	return transferID, reference
}

// settleTransferAt is settleTransfer with the settlement moment pinned, so a
// test can order the settled Transfers the daily Ledger reconciliation walks
// through. The Transfer's ID is "tr_" + slug.
func settleTransferAt(t *testing.T, pool *pgxpool.Pool, slug string, amountMinor int64, settledAt time.Time) (string, string) {
	t.Helper()
	transferID, reference := settleTransfer(t, pool, slug, amountMinor)
	if _, err := pool.Exec(context.Background(),
		`UPDATE transfers SET settled_at = $2 WHERE id = $1`, transferID, settledAt); err != nil {
		t.Fatalf("pin settled_at for %q: %v", slug, err)
	}
	return transferID, reference
}

// countReconciliationIssues reports how many issues of a kind are open against
// one Transfer.
func countReconciliationIssues(t *testing.T, pool *pgxpool.Pool, transferID string) int {
	t.Helper()
	var count int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM reconciliation_issues
		 WHERE kind = 'ledger_mismatch' AND transfer_id = $1 AND status = 'open'`,
		transferID).Scan(&count); err != nil {
		t.Fatalf("count reconciliation issues: %v", err)
	}
	return count
}

// The daily Ledger reconciliation compares the settled Transfers in PaySplit's
// books against the payment provider's record of truth. A Transfer PaySplit
// settled that the provider says it did not pay is a mismatch an operator must
// investigate, raised through the same reconciliation issue and alert the
// per-Transfer sweeps use (issue 24).
func TestLedgerReconciliationFlagsASettledTransferTheProviderDenied(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 8, 6, 30, 0, 0, lagos)

	transferID, reference := settleTransfer(t, pool, "denied", 250_000)
	payment := fake.NewPayment()
	payment.QueueLookupResult(provider.TransferResult{
		Reference: reference, Status: provider.TransferFailed, FailureReason: "reversed_by_bank",
	})
	runner := newRunnerWith(t, pool, jobs.Deps{Payment: payment})

	if _, err := runner.Enqueue(ctx, jobs.KindLedgerReconcile, "2026-12-08", now); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	summary, err := runner.RunDue(ctx, now, 10)
	if err != nil {
		t.Fatalf("RunDue() error = %v", err)
	}
	if summary.Failed > 0 || summary.Dead > 0 {
		t.Fatalf("ledger reconciliation did not run cleanly: %+v (%s)", summary, lastJobError(t, pool))
	}

	if got := countReconciliationIssues(t, pool, transferID); got != 1 {
		t.Errorf("open ledger_mismatch issues = %d, want 1", got)
	}

	var userID string
	if err := pool.QueryRow(ctx, `SELECT user_id FROM transfers WHERE id = $1`, transferID).Scan(&userID); err != nil {
		t.Fatalf("read transfer owner: %v", err)
	}
	var alerts int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM notifications WHERE user_id = $1 AND type = 'reconciliation_mismatch'`,
		userID).Scan(&alerts); err != nil {
		t.Fatalf("count alerts: %v", err)
	}
	if alerts != 1 {
		t.Errorf("reconciliation alerts = %d, want 1", alerts)
	}
}

// A settled Transfer the provider confirms is not a mismatch: the daily sweep
// leaves the books alone and alerts nobody (issue 24).
func TestLedgerReconciliationLeavesAnAgreedSettlementAlone(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 8, 6, 30, 0, 0, lagos)

	transferID, reference := settleTransfer(t, pool, "agreed", 250_000)
	payment := fake.NewPayment()
	payment.QueueLookupResult(provider.TransferResult{Reference: reference, Status: provider.TransferSuccess})
	runner := newRunnerWith(t, pool, jobs.Deps{Payment: payment})

	if _, err := runner.Enqueue(ctx, jobs.KindLedgerReconcile, "2026-12-08", now); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	summary, err := runner.RunDue(ctx, now, 10)
	if err != nil {
		t.Fatalf("RunDue() error = %v", err)
	}
	if summary.Succeeded != 1 {
		t.Fatalf("summary = %+v, want the sweep to succeed", summary)
	}
	if got := countReconciliationIssues(t, pool, transferID); got != 0 {
		t.Errorf("open ledger_mismatch issues = %d, want 0", got)
	}
	var alerts int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM notifications WHERE type = 'reconciliation_mismatch'`).Scan(&alerts); err != nil {
		t.Fatalf("count alerts: %v", err)
	}
	if alerts != 0 {
		t.Errorf("reconciliation alerts = %d, want 0", alerts)
	}
}

// A mismatch that persists is recorded once, not once per day: the daily sweep
// reuses the reconciliation issue path, which keeps a single open issue per
// Transfer (issue 24).
func TestLedgerReconciliationRecordsAPersistentMismatchOnce(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	ctx := context.Background()

	transferID, _ := settleTransfer(t, pool, "persistent", 250_000)
	payment := fake.NewPayment()
	runner := newRunnerWith(t, pool, jobs.Deps{Payment: payment})

	for _, day := range []struct {
		now time.Time
		key string
	}{
		{time.Date(2026, 12, 8, 6, 30, 0, 0, lagos), "2026-12-08"},
		{time.Date(2026, 12, 9, 6, 30, 0, 0, lagos), "2026-12-09"},
		{time.Date(2026, 12, 10, 6, 30, 0, 0, lagos), "2026-12-10"},
	} {
		// The provider has no record of a Transfer PaySplit settled.
		payment.SetLookupError(provider.ErrTransferNotFound)
		if _, err := runner.Enqueue(ctx, jobs.KindLedgerReconcile, day.key, day.now); err != nil {
			t.Fatalf("Enqueue() error = %v", err)
		}
		summary, err := runner.RunDue(ctx, day.now, 10)
		if err != nil {
			t.Fatalf("RunDue() error = %v", err)
		}
		if summary.Succeeded != 1 {
			t.Fatalf("sweep on %s = %+v, want it to succeed", day.key, summary)
		}
	}

	if got := countReconciliationIssues(t, pool, transferID); got != 1 {
		t.Errorf("open ledger_mismatch issues after three daily sweeps = %d, want 1", got)
	}
	var alerts int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM notifications WHERE type = 'reconciliation_mismatch'`).Scan(&alerts); err != nil {
		t.Fatalf("count alerts: %v", err)
	}
	if alerts != 1 {
		t.Errorf("reconciliation alerts after three daily sweeps = %d, want 1", alerts)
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
