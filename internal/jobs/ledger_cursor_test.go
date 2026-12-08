package jobs_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/jobs"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider/fake"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

// The daily Ledger reconciliation is bounded to handlerLimit settled Transfers
// per run (spec §15), so it has to walk through them rather than re-read the
// same oldest page every day. A sweep that always starts at the beginning looks
// at the same first fifty rows forever and never reaches a mismatch behind them.
//
// The walk position is carried in the job queue itself, so the next window
// resumes where the previous one stopped.
func TestLedgerReconciliationWalksTheSettledTransfersItIsBoundedTo(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	ctx := context.Background()

	// Ten settled Transfers, all older than the one whose settlement the
	// provider denies.
	references := []string{}
	for i := 0; i < 10; i++ {
		slug := fmt.Sprintf("past%02d", i)
		_, reference := settleTransferAt(t, pool, slug, 100_000+int64(i),
			time.Date(2026, 11, 1+i, 9, 0, 0, 0, time.UTC))
		references = append(references, reference)
	}
	newestID, newestReference := settleTransferAt(t, pool, "newest", 999_000,
		time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))

	payment := fake.NewPayment()
	// The provider agrees on every reference it has seen settled, and reports
	// the newest one failed: that is the mismatch the sweep is looking for.
	for _, reference := range references {
		payment.QueueLookupResult(provider.TransferResult{
			Reference: reference, Status: provider.TransferSuccess,
		})
	}
	payment.QueueLookupResult(provider.TransferResult{
		Reference: newestReference, Status: provider.TransferFailed, FailureReason: "reversed_by_bank",
	})

	runner := newRunnerWith(t, pool, jobs.Deps{Payment: payment})
	now := time.Date(2026, 12, 8, 6, 30, 0, 0, lagos)
	if _, err := runner.Enqueue(ctx, jobs.KindLedgerReconcile, "2026-12-08", now); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	summary, err := runner.RunDue(ctx, now, 10)
	if err != nil {
		t.Fatalf("RunDue() error = %v", err)
	}
	if summary.Failed > 0 || summary.Dead > 0 {
		t.Fatalf("sweep did not run cleanly: %+v (%s)", summary, lastJobError(t, pool))
	}
	if got := countReconciliationIssues(t, pool, newestID); got != 1 {
		t.Errorf("open ledger_mismatch issues for the newest transfer = %d, want 1", got)
	}

	// The next window is a new job row, so it has to pick the position up from
	// where the previous run stopped rather than starting at the oldest settled
	// Transfer again.
	before := payment.LookupTransferCalls()
	next := time.Date(2026, 12, 9, 6, 30, 0, 0, lagos)
	if _, err := runner.Enqueue(ctx, jobs.KindLedgerReconcile, "2026-12-09", next); err != nil {
		t.Fatalf("Enqueue(next) error = %v", err)
	}
	if _, err := runner.RunDue(ctx, next, 10); err != nil {
		t.Fatalf("RunDue(next) error = %v", err)
	}
	if calls := payment.LookupTransferCalls() - before; calls != 0 {
		t.Errorf("the next sweep looked up %d transfers, want 0: it must resume past the "+
			"settled transfers the previous sweep already checked", calls)
	}

	// A settlement that arrives after the walk passed it is still reached: the
	// position is a floor, not a filter that hides anything newer.
	if _, err := pool.Exec(ctx,
		`UPDATE transfers SET settled_at = $2 WHERE id = $1`,
		newestID, time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("re-settle newest transfer: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE transfers SET settled_at = $2 WHERE id = $1`,
		"tr_past00", time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("re-settle oldest transfer: %v", err)
	}
	payment.QueueLookupResult(provider.TransferResult{
		Reference: references[0], Status: provider.TransferFailed, FailureReason: "reversed_by_bank",
	})
	later := time.Date(2026, 12, 22, 6, 30, 0, 0, lagos)
	if _, err := runner.Enqueue(ctx, jobs.KindLedgerReconcile, "2026-12-22", later); err != nil {
		t.Fatalf("Enqueue(later) error = %v", err)
	}
	if _, err := runner.RunDue(ctx, later, 10); err != nil {
		t.Fatalf("RunDue(later) error = %v", err)
	}
	if got := countReconciliationIssues(t, pool, "tr_past00"); got != 1 {
		t.Errorf("open ledger_mismatch issues for the re-settled transfer = %d, want 1: "+
			"a settlement newer than the walk position must still be checked", got)
	}
}

// The walk position a sweep leaves behind is on its job row, so a worker that
// restarts picks the walk up rather than starting the list over.
func TestLedgerReconciliationRecordsWhereItStopped(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	ctx := context.Background()

	transferID, _ := settleTransferAt(t, pool, "stopped", 250_000,
		time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))

	payment := fake.NewPayment()
	payment.SetLookupError(provider.ErrTransferNotFound)
	runner := newRunnerWith(t, pool, jobs.Deps{Payment: payment})

	now := time.Date(2026, 12, 8, 6, 30, 0, 0, lagos)
	if _, err := runner.Enqueue(ctx, jobs.KindLedgerReconcile, "2026-12-08", now); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	if _, err := runner.RunDue(ctx, now, 10); err != nil {
		t.Fatalf("RunDue() error = %v", err)
	}

	payload := ledgerWalkPosition(t, pool)
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("encode payload %v: %v", payload, err)
	}
	wrapped := struct {
		Cursor struct {
			ID        string `json:"id"`
			SettledAt string `json:"settled_at"`
		} `json:"cursor"`
	}{}
	if err := json.Unmarshal(encoded, &wrapped); err != nil {
		t.Fatalf("decode payload %s: %v", encoded, err)
	}
	cursor := wrapped.Cursor
	if cursor.ID != transferID || cursor.SettledAt == "" {
		t.Errorf("walk position = %s, want it to name the last settled transfer checked (%s)",
			encoded, transferID)
	}
}

// A sweep the provider refused to answer is not allowed to walk past the
// Transfers it never checked: the position stays where it was, so the next
// attempt looks at them again.
func TestLedgerReconciliationDoesNotWalkPastAFailedLookup(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	ctx := context.Background()

	_, olderReference := settleTransferAt(t, pool, "unreachable", 100_000,
		time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC))
	_, newestReference := settleTransferAt(t, pool, "after", 200_000,
		time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))

	payment := fake.NewPayment()
	// The first lookup fails, which stops the sweep where it stands.
	payment.SetLookupError(errors.New("jobs: look up settled transfer: connection reset"))
	runner := newRunnerWith(t, pool, jobs.Deps{Payment: payment})

	now := time.Date(2026, 12, 8, 6, 30, 0, 0, lagos)
	if _, err := runner.Enqueue(ctx, jobs.KindLedgerReconcile, "2026-12-08", now); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	if _, err := runner.RunDue(ctx, now, 10); err != nil {
		t.Fatalf("RunDue() error = %v", err)
	}

	// The sweep stopped on its first Transfers, so it walked past nothing.
	payload := ledgerWalkPosition(t, pool)
	if len(payload) != 0 {
		t.Errorf("walk position = %v, want none: a sweep that never got an answer must not "+
			"walk past the transfers it did not check", payload)
	}

	// Once the provider answers, both Transfers are still in front of it.
	payment.SetLookupError(nil)
	payment.QueueLookupResult(provider.TransferResult{Reference: olderReference, Status: provider.TransferSuccess})
	payment.QueueLookupResult(provider.TransferResult{Reference: newestReference, Status: provider.TransferSuccess})
	before := payment.LookupTransferCalls()
	next := time.Date(2026, 12, 9, 6, 30, 0, 0, lagos)
	if _, err := runner.Enqueue(ctx, jobs.KindLedgerReconcile, "2026-12-09", next); err != nil {
		t.Fatalf("Enqueue(next) error = %v", err)
	}
	if _, err := runner.RunDue(ctx, next, 10); err != nil {
		t.Fatalf("RunDue(next) error = %v", err)
	}
	if got := payment.LookupTransferCalls() - before; got != 2 {
		t.Errorf("the next sweep looked up %d transfers, want 2: neither was checked before", got)
	}
}

// ledgerWalkPosition reads the walk position the Ledger sweep keeps on its own
// queue row.
func ledgerWalkPosition(t *testing.T, pool *pgxpool.Pool) map[string]any {
	t.Helper()
	var payload map[string]any
	err := pool.QueryRow(context.Background(),
		`SELECT payload FROM jobs WHERE kind = 'ledger_reconcile' AND dedupe_key = 'ledger_reconcile:cursor'`,
	).Scan(&payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		t.Fatalf("read ledger walk position: %v", err)
	}
	return payload
}
