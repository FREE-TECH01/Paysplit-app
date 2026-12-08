// Package jobs runs background work on a PostgreSQL job table (ADR 0005).
//
// The scheduler owns the recurring work — Transfer retries, Reconciliation,
// the DVA sweep, Salary Account provisioning retry, reminders, summaries, the
// notification outbox, and lifecycle cleanup. Each scheduled window is a job
// row keyed by its window, so a repeated tick enqueues nothing new. A worker
// claims due rows with FOR UPDATE SKIP LOCKED: two workers never run the same
// job, a failed job backs off exponentially up to a bounded number of attempts
// before it is dead-lettered, and a worker that dies mid-run leaves a stale
// lease the next worker reclaims.
package jobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/dblock"
	"github.com/FREE-TECH01/Paysplit-app/internal/id"
)

// Job status values.
const (
	StatusPending = "pending"
	StatusRunning = "running"
	StatusDone    = "done"
	StatusDead    = "dead"
)

// MaxAttempts is the default retry ceiling of one job (spec §15: bounded
// attempts, dead-letter state).
const MaxAttempts = 5

const (
	// lease is how long a claimed job stays exclusive. A worker that dies
	// mid-run leaves the row 'running'; after the lease another worker
	// reclaims it, so a restart never loses in-flight work.
	lease = 10 * time.Minute
	// defaultLimit bounds one claim, so a tick does a predictable amount of
	// work even when the queue is backed up.
	defaultLimit = 50
	// baseBackoff is the first retry wait; each later attempt doubles it.
	baseBackoff = time.Minute
	// maxBackoff caps the exponential wait between attempts.
	maxBackoff = time.Hour
)

// Kind is the unit of work a job names.
type Kind = string

// Job kinds the scheduler enqueues (spec §15).
const (
	KindTransferRetry        Kind = "transfer_retry"
	KindTransferReconcile    Kind = "transfer_reconcile"
	KindDVAReconcile         Kind = "dva_reconcile"
	KindLedgerReconcile      Kind = "ledger_reconcile"
	KindSalaryProvisionRetry Kind = "salary_provision_retry"
	KindPaydayReminder       Kind = "payday_reminder"
	KindMonthlySummary       Kind = "monthly_summary"
	KindOutboxDispatch       Kind = "outbox_dispatch"
	KindSessionCleanup       Kind = "session_cleanup"
	KindIdempotencyCleanup   Kind = "idempotency_cleanup"
)

// Handler runs one claimed job. Returning an error backs the job off or, once
// its attempts are spent, moves it to the dead-letter state.
type Handler func(ctx context.Context, job Job) error

// Job is one row of the queue.
type Job struct {
	ID          string
	Kind        Kind
	DedupeKey   string
	Status      string
	RunAt       time.Time
	Attempts    int
	MaxAttempts int
	LastError   string
	LockedAt    *time.Time
	LockedBy    string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	CompletedAt *time.Time
	// Payload is the state the job carries: the walk position of a bounded
	// sweep, for example. It is read by the handler that owns the kind.
	Payload map[string]any
}

// Summary is what one worker sweep did. Tick adds the scheduler's result.
type Summary struct {
	// Leader reports whether this tick held scheduler leadership and
	// enqueued the due windows.
	Leader    bool
	Scheduled int
	Claimed   int
	Succeeded int
	Failed    int
	Dead      int
}

// Runner schedules, claims, and executes jobs against a pool.
type Runner struct {
	pool     *pgxpool.Pool
	logger   *slog.Logger
	handlers map[Kind]Handler
	deps     Deps
	workerID string
}

// New builds a Runner and registers the production handlers whose dependencies
// are supplied. Dependencies left nil leave their job kind unregistered, which
// keeps a partially built service (and focused tests) from claiming work it
// cannot do.
func New(pool *pgxpool.Pool, logger *slog.Logger, deps Deps) *Runner {
	if logger == nil {
		logger = slog.Default()
	}
	runner := &Runner{
		pool:     pool,
		logger:   logger,
		handlers: map[Kind]Handler{},
		deps:     deps,
		workerID: newWorkerID(),
	}
	runner.registerDefaults(deps)
	return runner
}

// Pool exposes the underlying pool for tests and transaction-scoped callers.
func (r *Runner) Pool() *pgxpool.Pool { return r.pool }

// Register installs the handler for a job kind, replacing any previous one.
func (r *Runner) Register(kind Kind, handler Handler) {
	r.handlers[kind] = handler
}

// Enqueue inserts a job that may run at runAt. An empty dedupeKey is one-off
// work; a non-empty key makes the same kind and window a no-op, which is what
// keeps a repeated tick from scheduling the same window twice. It reports
// whether a row was inserted.
func (r *Runner) Enqueue(ctx context.Context, kind Kind, dedupeKey string, runAt time.Time) (bool, error) {
	if r.pool == nil {
		return false, errors.New("jobs: a database pool is required")
	}
	if kind == "" {
		return false, errors.New("jobs: a job kind is required")
	}
	if runAt.IsZero() {
		runAt = time.Now().UTC()
	}
	jobID, err := id.New("job_")
	if err != nil {
		return false, err
	}
	tag, err := r.pool.Exec(ctx,
		`INSERT INTO jobs (id, kind, dedupe_key, status, run_at, max_attempts)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 ON CONFLICT (kind, dedupe_key) WHERE dedupe_key <> '' DO NOTHING`,
		jobID, kind, dedupeKey, StatusPending, runAt, MaxAttempts)
	if err != nil {
		return false, fmt.Errorf("jobs: enqueue %s: %w", kind, err)
	}
	return tag.RowsAffected() == 1, nil
}

// Get returns one job by ID.
func (r *Runner) Get(ctx context.Context, jobID string) (*Job, error) {
	job := &Job{}
	err := r.pool.QueryRow(ctx,
		`SELECT id, kind, dedupe_key, status, run_at, attempts, max_attempts,
		        last_error, locked_at, locked_by, created_at, updated_at, completed_at, payload
		 FROM jobs WHERE id = $1`, jobID).
		Scan(&job.ID, &job.Kind, &job.DedupeKey, &job.Status, &job.RunAt,
			&job.Attempts, &job.MaxAttempts, &job.LastError, &job.LockedAt,
			&job.LockedBy, &job.CreatedAt, &job.UpdatedAt, &job.CompletedAt, &job.Payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("jobs: job %q not found", jobID)
	}
	if err != nil {
		return nil, fmt.Errorf("jobs: load job: %w", err)
	}
	return job, nil
}

// Schedule enqueues the recurring windows that are due at now. It only runs
// while holding scheduler leadership — a PostgreSQL advisory lock — so exactly
// one process schedules scheduled work even when several cogs run.
func (r *Runner) Schedule(ctx context.Context, now time.Time) (int, bool, error) {
	if r.pool == nil {
		return 0, false, errors.New("jobs: a database pool is required")
	}
	key, err := dblock.Key("jobs-scheduler", "global")
	if err != nil {
		return 0, false, err
	}

	conn, err := r.pool.Acquire(ctx)
	if err != nil {
		return 0, false, fmt.Errorf("jobs: acquire scheduler connection: %w", err)
	}
	defer conn.Release()

	var leader bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&leader); err != nil {
		return 0, false, fmt.Errorf("jobs: acquire scheduler lock: %w", err)
	}
	if !leader {
		return 0, false, nil
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, key)
	}()

	scheduled := 0
	for _, due := range DueSchedules(now) {
		if _, ok := r.handlers[due.Kind]; !ok {
			continue
		}
		inserted, err := r.Enqueue(ctx, due.Kind, due.DedupeKey, now)
		if err != nil {
			return scheduled, true, err
		}
		if inserted {
			scheduled++
		}
	}
	return scheduled, true, nil
}

// Tick is the unit of work both the in-process loop and POST /internal/tick
// run: schedule the due windows, then drain due jobs. Repeating it is safe:
// scheduling is deduplicated by window and claiming is exclusive.
func (r *Runner) Tick(ctx context.Context, now time.Time) (Summary, error) {
	scheduled, leader, err := r.Schedule(ctx, now)
	if err != nil {
		return Summary{Scheduled: scheduled, Leader: leader}, err
	}
	summary, err := r.RunDue(ctx, now, defaultLimit)
	summary.Scheduled = scheduled
	summary.Leader = leader
	return summary, err
}

// RunDue claims the due jobs and executes them. Claims use FOR UPDATE SKIP
// LOCKED, so two workers never run the same job; a running job whose lease has
// gone stale is reclaimed, which is how a restarted worker recovers the work a
// dead one held.
func (r *Runner) RunDue(ctx context.Context, now time.Time, limit int) (Summary, error) {
	if r.pool == nil {
		return Summary{}, errors.New("jobs: a database pool is required")
	}
	if limit <= 0 {
		limit = defaultLimit
	}
	claimed, err := r.claimDue(ctx, now, limit)
	if err != nil {
		return Summary{}, err
	}

	summary := Summary{Claimed: len(claimed)}
	for _, job := range claimed {
		if job.Attempts > job.MaxAttempts {
			// A worker died on the final attempt; the job is already spent.
			if err := r.deadLetter(ctx, job.ID, "attempts exhausted", now); err != nil {
				return summary, err
			}
			summary.Dead++
			continue
		}
		handler, ok := r.handlers[job.Kind]
		if !ok {
			// No handler means the service cannot do this work; leave a
			// clear reason rather than retrying blindly forever.
			dead, err := r.fail(ctx, job, fmt.Errorf("no handler registered for %q", job.Kind), now)
			if err != nil {
				return summary, err
			}
			if dead {
				summary.Dead++
			} else {
				summary.Failed++
			}
			continue
		}

		if err := handler(ctx, job); err != nil {
			if ctx.Err() != nil {
				// Shutdown interrupted the job: leave it running so the lease
				// expiry hands it to the next worker rather than losing it.
				return summary, ctx.Err()
			}
			r.logger.Error("background job failed", "kind", job.Kind, "job", job.ID, "error_type", fmt.Sprintf("%T", err))
			dead, failErr := r.fail(ctx, job, err, now)
			if failErr != nil {
				return summary, failErr
			}
			if dead {
				summary.Dead++
			} else {
				summary.Failed++
			}
			continue
		}
		if err := r.complete(ctx, job.ID, now); err != nil {
			return summary, err
		}
		summary.Succeeded++
	}
	return summary, nil
}

func (r *Runner) claimDue(ctx context.Context, now time.Time, limit int) ([]Job, error) {
	staleBefore := now.Add(-lease)
	rows, err := r.pool.Query(ctx,
		`WITH due AS (
			SELECT id FROM jobs
			WHERE (status = $4 AND run_at <= $1)
			   OR (status = $5 AND locked_at IS NOT NULL AND locked_at <= $2)
			ORDER BY run_at, id
			FOR UPDATE SKIP LOCKED
			LIMIT $3
		)
		UPDATE jobs j
		SET status = $5, locked_at = $1, locked_by = $6, attempts = attempts + 1, updated_at = now()
		FROM due WHERE j.id = due.id
		RETURNING j.id, j.kind, j.dedupe_key, j.status, j.run_at, j.attempts, j.max_attempts,
		          j.last_error, j.locked_at, j.locked_by, j.created_at, j.updated_at, j.completed_at,
		  j.payload`,
		now, staleBefore, limit, StatusPending, StatusRunning, r.workerID)
	if err != nil {
		return nil, fmt.Errorf("jobs: claim due jobs: %w", err)
	}
	defer rows.Close()

	claimed := []Job{}
	for rows.Next() {
		job := Job{}
		if err := rows.Scan(&job.ID, &job.Kind, &job.DedupeKey, &job.Status, &job.RunAt,
			&job.Attempts, &job.MaxAttempts, &job.LastError, &job.LockedAt, &job.LockedBy,
			&job.CreatedAt, &job.UpdatedAt, &job.CompletedAt, &job.Payload); err != nil {
			return nil, fmt.Errorf("jobs: scan claimed job: %w", err)
		}
		claimed = append(claimed, job)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("jobs: claimed jobs: %w", err)
	}
	return claimed, nil
}

func (r *Runner) complete(ctx context.Context, jobID string, now time.Time) error {
	if _, err := r.pool.Exec(ctx,
		`UPDATE jobs
		 SET status = $2, locked_at = NULL, locked_by = '', last_error = '',
		     completed_at = $3, updated_at = now()
		 WHERE id = $1`,
		jobID, StatusDone, now); err != nil {
		return fmt.Errorf("jobs: complete job: %w", err)
	}
	return nil
}

// fail backs a job off for another attempt, or moves it to the dead-letter
// state once its attempts are spent. It reports whether the job is now dead.
func (r *Runner) fail(ctx context.Context, job Job, cause error, now time.Time) (bool, error) {
	if job.Attempts >= job.MaxAttempts {
		return true, r.deadLetter(ctx, job.ID, cause.Error(), now)
	}
	runAt := now.Add(backoffFor(job.Attempts))
	if _, err := r.pool.Exec(ctx,
		`UPDATE jobs
		 SET status = $2, run_at = $3, last_error = $4,
		     locked_at = NULL, locked_by = '', updated_at = now()
		 WHERE id = $1`,
		job.ID, StatusPending, runAt, cause.Error()); err != nil {
		return false, fmt.Errorf("jobs: schedule retry: %w", err)
	}
	return false, nil
}

func (r *Runner) deadLetter(ctx context.Context, jobID, reason string, now time.Time) error {
	if _, err := r.pool.Exec(ctx,
		`UPDATE jobs
		 SET status = $2, last_error = $3, locked_at = NULL, locked_by = '',
		     completed_at = $4, updated_at = now()
		 WHERE id = $1`,
		jobID, StatusDead, reason, now); err != nil {
		return fmt.Errorf("jobs: dead-letter job: %w", err)
	}
	return nil
}

// backoffFor is the wait before retry n, counted from one: a minute, then two,
// four, eight, capped at an hour. It is exponential, so a failing dependency is
// not hammered while a transient one is retried soon.
func backoffFor(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	delay := baseBackoff
	for i := 1; i < attempts; i++ {
		delay *= 2
		if delay >= maxBackoff {
			return maxBackoff
		}
	}
	return delay
}

func newWorkerID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "worker"
	}
	return "worker_" + hex.EncodeToString(buf[:])
}
