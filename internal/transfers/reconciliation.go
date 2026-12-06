package transfers

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/id"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
)

// Reconciliation issue kinds.
const (
	IssueStatusMismatch = "transfer_status_mismatch"
	IssueAmountMismatch = "transfer_amount_mismatch"
	IssueUnsettled      = "transfer_unsettled"
)

// alertType is the in-app notice a mismatch raises for the affected User.
const alertType = "reconciliation_mismatch"

// Reconcile polls the provider for the Transfers still in flight and brings
// PaySplit's record in line with what the provider says (spec §10). It is the
// unit of work the scheduler drives every five minutes; a missed webhook is
// recovered here rather than leaving money in TRANSFERS_PAYABLE for good.
func (s *Store) Reconcile(ctx context.Context, now time.Time, limit int) ([]*Transfer, error) {
	if limit <= 0 {
		limit = 50
	}
	ids, err := s.pollableTransfers(ctx, now, limit)
	if err != nil {
		return nil, err
	}

	checked := make([]*Transfer, 0, len(ids))
	for _, transferID := range ids {
		transfer, err := s.reconcileOne(ctx, transferID)
		if err != nil {
			return nil, err
		}
		if transfer != nil {
			checked = append(checked, transfer)
		}
	}
	return checked, nil
}

// pollableTransfers lists the Transfers whose outcome PaySplit is waiting on:
// ones an attempt was made for and that have not settled.
func (s *Store) pollableTransfers(ctx context.Context, now time.Time, limit int) ([]string, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id FROM transfers
		 WHERE status IN ($1, $2, $3) AND initiated_at IS NOT NULL
		 ORDER BY initiated_at, id
		 LIMIT $4`,
		StatusPending, StatusProcessing, StatusRetrying, limit)
	if err != nil {
		return nil, fmt.Errorf("transfers: list transfers to reconcile: %w", err)
	}
	defer rows.Close()

	ids := []string{}
	for rows.Next() {
		var transferID string
		if err := rows.Scan(&transferID); err != nil {
			return nil, fmt.Errorf("transfers: scan transfer to reconcile: %w", err)
		}
		ids = append(ids, transferID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("transfers: transfers to reconcile: %w", err)
	}
	return ids, nil
}

// reconcileOne asks the provider about one Transfer and applies what it says.
// A nil Transfer means the provider confirmed what PaySplit already believed.
func (s *Store) reconcileOne(ctx context.Context, transferID string) (*Transfer, error) {
	transfer, err := s.Get(ctx, transferID)
	if err != nil {
		return nil, err
	}

	result, err := s.provider.LookupTransfer(ctx, transfer.ProviderReference)
	if err != nil {
		if errors.Is(err, provider.ErrTransferNotFound) {
			// A Transfer that is retrying with uncertain=true had an attempt that
			// may or may not have reached the provider. The next retry will call
			// reconcileBeforeRetry to resolve the uncertainty, so raising an issue
			// here would be a false positive (defect 4). Only flag the mismatch
			// for Transfers that are not in the retry-uncertain state.
			if transfer.Status != StatusRetrying || !transfer.Uncertain {
				if recordErr := s.recordIssueOutside(ctx, transfer, IssueUnsettled,
					"a settled provider transfer", "no provider record",
					"PaySplit holds committed money the provider has no record of."); recordErr != nil {
					return nil, recordErr
				}
			}
			return transfer, nil
		}
		// The provider is unreachable: look again on the next run.
		return nil, nil
	}

	switch result.Status {
	case provider.TransferSuccess:
		settled, settleErr := s.settle(ctx, transfer.ID)
		return settled, settleErr
	case provider.TransferFailed:
		reason, message, _, _ := classify(errors.New(result.FailureReason))
		failed, failErr := s.fail(ctx, transfer, reason, message)
		return failed, failErr
	}
	// Still in flight at the provider: nothing to correct.
	return nil, nil
}

// recordIssueOutside opens a Reconciliation issue outside a business
// transaction, so a mismatch found by the Reconciliation job is recorded even
// though no Transfer moved.
func (s *Store) recordIssueOutside(ctx context.Context, transfer *Transfer, kind, expected, observed, detail string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("transfers: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := recordIssue(ctx, tx, transfer, kind, expected, observed, detail); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("transfers: commit reconciliation issue: %w", err)
	}
	return nil
}

// recordIssue opens a Reconciliation issue for one Transfer and alerts the User
// it belongs to (spec §10). At most one open issue exists per Transfer per kind,
// so a Reconciliation run that keeps seeing the same mismatch records it once
// instead of once per poll.
func recordIssue(ctx context.Context, tx pgx.Tx, transfer *Transfer, kind, expected, observed, detail string) error {
	issueID, err := id.New("ri_")
	if err != nil {
		return fmt.Errorf("transfers: %w", err)
	}
	tag, err := tx.Exec(ctx,
		`INSERT INTO reconciliation_issues
		 (id, kind, transfer_id, user_id, expected, observed, detail)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)
		 ON CONFLICT DO NOTHING`,
		issueID, kind, transfer.ID, transfer.UserID, expected, observed, detail)
	if err != nil {
		return fmt.Errorf("transfers: record reconciliation issue: %w", err)
	}
	if tag.RowsAffected() == 0 {
		// The issue is already open; the alert with it has already gone out.
		return nil
	}

	notificationID, err := id.New("nt_")
	if err != nil {
		return fmt.Errorf("transfers: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO notifications (id, user_id, type, title, body)
		 VALUES ($1, $2, $3, $4, $5)`,
		notificationID, transfer.UserID, alertType,
		"A transfer needs review",
		"One of your transfers did not match our records. We are checking it with our payment provider and nothing will be paid twice."); err != nil {
		return fmt.Errorf("transfers: raise reconciliation alert: %w", err)
	}
	return nil
}
