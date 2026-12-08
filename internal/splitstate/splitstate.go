// Package splitstate owns the Split Execution state machine that spans the
// Split Engine and the Transfer path: what one Allocation outcome is worth and
// what the Allocations of an execution add up to (spec §8).
//
// Both packages write inside their own transaction, so the money movement, the
// Allocation, the execution status, and the matrix's notification rows commit
// together or not at all (spec §13).
package splitstate

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/notifications"
)

// Execution status values (spec §8).
const (
	ExecutionPending            = "pending"
	ExecutionSuccessful         = "successful"
	ExecutionPartiallyCompleted = "partially_completed"
	ExecutionFailed             = "failed"
)

// Allocation status values (spec §2).
const (
	AllocationPending  = "pending"
	AllocationSuccess  = "success"
	AllocationSkipped  = "skipped"
	AllocationFailed   = "failed"
	AllocationRetrying = "retrying"
)

// Reasons an Allocation is skipped without moving money (spec §8).
const (
	SkipInsufficientFunds = "insufficient_funds"
	SkipZeroAmount        = "zero_amount"
	// SkipDestinationUnavailable reports a Destination the engine may not
	// pay: the Wallet it targets is soft-deleted, so earmarking money into
	// it would leave funds nobody can see (spec §7).
	SkipDestinationUnavailable = "destination_unavailable"
)

// RecordAllocation applies one Transfer's answer to its Allocation and
// finalizes the owning execution. The failed reason is read from the Transfer
// row, so a failed Allocation has an actionable reason without pretending the
// Allocation was skipped.
//
// A settlement that the bank later reverses does not reopen a decided
// execution: the split run did happen, and the reversal is the Transfer's own
// failure (spec §8 finalizes a run when its Transfers settle).
func RecordAllocation(ctx context.Context, tx pgx.Tx, allocationID, status string) error {
	var current, executionID, userID string
	if err := tx.QueryRow(ctx,
		`SELECT status, split_execution_id, user_id
		 FROM split_allocations WHERE id = $1 FOR UPDATE`,
		allocationID).Scan(&current, &executionID, &userID); err != nil {
		return fmt.Errorf("splitstate: lock allocation: %w", err)
	}
	if current == AllocationSuccess && status == AllocationFailed {
		return nil
	}
	if _, err := tx.Exec(ctx,
		`UPDATE split_allocations SET status = $2, updated_at = now() WHERE id = $1`,
		allocationID, status); err != nil {
		return fmt.Errorf("splitstate: record allocation outcome: %w", err)
	}
	return Finalize(ctx, tx, executionID, userID)
}

// Finalize recomputes a Split Execution from its Allocations and announces its
// outcome once it is decided. A run with a Transfer in flight or retrying stays
// pending until every Transfer settles (spec §8).
//
// The execution row is locked so two Transfers settling at once cannot
// interleave the counts and the update. Re-finalizing an unchanged status does
// not notify again (story 98).
func Finalize(ctx context.Context, tx pgx.Tx, executionID, userID string) error {
	var previous, previousReason string
	if err := tx.QueryRow(ctx,
		`SELECT status, failure_reason FROM split_executions WHERE id = $1 FOR UPDATE`,
		executionID).Scan(&previous, &previousReason); err != nil {
		return fmt.Errorf("splitstate: lock split execution: %w", err)
	}

	var inFlight, succeeded, undecided, insufficientFunds int
	var skippedReason, transferReason string
	if err := tx.QueryRow(ctx,
		`SELECT count(*) FILTER (WHERE a.status IN ($2, $3)),
		        count(*) FILTER (WHERE a.status = $4),
		        count(*) FILTER (WHERE a.status IN ($5, $6)),
		        count(*) FILTER (WHERE a.status = $5 AND a.skip_reason = $7),
		        coalesce(min(a.skip_reason) FILTER (WHERE a.status = $5 AND a.skip_reason <> ''), ''),
		        coalesce(min(t.failure_reason) FILTER (WHERE a.status = $6 AND t.failure_reason <> ''), '')
		 FROM split_allocations a
		 LEFT JOIN transfers t ON t.allocation_id = a.id
		 WHERE a.split_execution_id = $1`,
		executionID,
		AllocationPending, AllocationRetrying,
		AllocationSuccess,
		AllocationSkipped, AllocationFailed,
		SkipInsufficientFunds).Scan(
		&inFlight, &succeeded, &undecided, &insufficientFunds,
		&skippedReason, &transferReason); err != nil {
		return fmt.Errorf("splitstate: count split allocations: %w", err)
	}

	// Insufficient funds is an optional in-app alert in its own right: it is
	// known as soon as a rule is skipped, whether or not the run is decided.
	if insufficientFunds > 0 {
		if err := notifications.Enqueue(ctx, tx, notifications.EnqueueInput{
			EventKey: notifications.EventInsufficientFunds, UserID: userID,
			Title: "Some splits were skipped", Body: "Some of your splits did not have enough funds this time. Your remaining salary stays in your account.",
			OccurrenceID: executionID,
		}); err != nil {
			return err
		}
	}

	status := ExecutionSuccessful
	failureReason := ""
	switch {
	case inFlight > 0:
		status = ExecutionPending
	case succeeded == 0 && undecided > 0:
		status = ExecutionFailed
		switch {
		case transferReason != "":
			failureReason = transferReason
		case insufficientFunds > 0:
			failureReason = SkipInsufficientFunds
		default:
			failureReason = skippedReason
		}
	case succeeded > 0 && undecided > 0:
		status = ExecutionPartiallyCompleted
	}

	if status == previous && failureReason == previousReason {
		return nil
	}
	if _, err := tx.Exec(ctx,
		`UPDATE split_executions
		 SET status = $2, failure_reason = $3, updated_at = now()
		 WHERE id = $1`,
		executionID, status, failureReason); err != nil {
		return fmt.Errorf("splitstate: finalize split execution: %w", err)
	}
	if status == ExecutionPending || status == previous {
		return nil
	}

	eventKey := notifications.EventSplitCompleted
	title, body := "Split completed", "Your salary splits completed successfully."
	switch status {
	case ExecutionPartiallyCompleted:
		eventKey = notifications.EventSplitPartial
		title, body = "Split partially completed", "Some of your salary splits completed and others were skipped or failed."
	case ExecutionFailed:
		eventKey = notifications.EventSplitFailed
		title, body = "Split failed", "None of your salary splits could be funded this time."
	}
	// The execution is the occurrence. A run that changes outcome (a failed
	// Transfer retried to success) gets the new event's row, while repeating
	// the same outcome never spams the User (story 98).
	return notifications.Enqueue(ctx, tx, notifications.EnqueueInput{
		EventKey: eventKey, UserID: userID,
		Title: title, Body: body,
		OccurrenceID: executionID,
	})
}
