package transfers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/notifications"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
)

// Payment callback events that move a Transfer (spec §12).
const (
	EventTransferSuccess  = "transfer.success"
	EventTransferFailed   = "transfer.failed"
	EventTransferReversed = "transfer.reversed"
)

// What PaySplit did with one callback. A duplicate or unknown event is
// acknowledged without side effects, which is what lets the provider redeliver
// safely.
const (
	WebhookApplied   = "applied"
	WebhookDuplicate = "duplicate"
	WebhookUnknown   = "unknown"
	WebhookMismatch  = "mismatch"
)

// WebhookOutcome is the result of applying one payment callback.
type WebhookOutcome struct {
	State    string
	Transfer *Transfer
}

// ApplyWebhook settles, fails, or reverses one Transfer from a signed payment
// callback. The event is claimed by provider and event ID inside the same
// transaction that moves the money, so a redelivery is acknowledged without
// settling twice and a crash cannot leave a claimed event unapplied.
func (s *Store) ApplyWebhook(ctx context.Context, event provider.PaymentEvent) (*WebhookOutcome, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("transfers: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	raw, err := json.Marshal(event)
	if err != nil {
		return nil, fmt.Errorf("transfers: encode webhook event: %w", err)
	}

	var transferID string
	err = tx.QueryRow(ctx,
		`SELECT id FROM transfers WHERE provider_reference = $1`, event.Reference).Scan(&transferID)
	if errors.Is(err, pgx.ErrNoRows) {
		// An event for a Transfer PaySplit does not know is recorded and
		// acknowledged; inventing one would create money out of nothing.
		if _, recordErr := tx.Exec(ctx,
			`INSERT INTO payment_webhook_events
			 (provider, event_id, event_type, provider_reference, raw_payload)
			 VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING`,
			Provider, event.EventID, event.Type, event.Reference, json.RawMessage(raw)); recordErr != nil {
			return nil, fmt.Errorf("transfers: record webhook event: %w", recordErr)
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, fmt.Errorf("transfers: commit webhook event: %w", err)
		}
		return &WebhookOutcome{State: WebhookUnknown}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("transfers: find transfer: %w", err)
	}

	tag, err := tx.Exec(ctx,
		`INSERT INTO payment_webhook_events
		 (provider, event_id, event_type, provider_reference, raw_payload, transfer_id)
		 VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT DO NOTHING`,
		Provider, event.EventID, event.Type, event.Reference, json.RawMessage(raw), transferID)
	if err != nil {
		return nil, fmt.Errorf("transfers: claim webhook event: %w", err)
	}
	if tag.RowsAffected() == 0 {
		// PayStack redelivers. The event is already recorded, so nothing moves.
		if err := tx.Commit(ctx); err != nil {
			return nil, fmt.Errorf("transfers: commit webhook event: %w", err)
		}
		transfer, err := s.Get(ctx, transferID)
		if err != nil {
			return nil, err
		}
		return &WebhookOutcome{State: WebhookDuplicate, Transfer: transfer}, nil
	}

	outcome, err := s.applyWebhookEvent(ctx, tx, transferID, event)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("transfers: commit webhook: %w", err)
	}
	outcome.Transfer, err = s.Get(ctx, transferID)
	if err != nil {
		return nil, err
	}
	return outcome, nil
}

// applyWebhookEvent moves one Transfer according to the callback it received.
func (s *Store) applyWebhookEvent(ctx context.Context, tx pgx.Tx, transferID string, event provider.PaymentEvent) (*WebhookOutcome, error) {
	transfer, err := lock(ctx, tx, transferID)
	if err != nil {
		return nil, err
	}

	switch event.Type {
	case EventTransferSuccess:
		if transfer.Status == StatusSuccess {
			return &WebhookOutcome{State: WebhookApplied, Transfer: transfer}, nil
		}
		if mismatch, detail := amountMismatch(transfer, event); mismatch {
			// Settling a different amount than PaySplit committed would put the
			// Ledger out of step with the provider, so a human looks at it.
			if err := recordIssue(ctx, tx, transfer, IssueAmountMismatch,
				fmt.Sprintf("%d minor", transfer.AmountMinor), detail,
				"The provider settled a different amount than PaySplit committed."); err != nil {
				return nil, err
			}
			return &WebhookOutcome{State: WebhookMismatch, Transfer: transfer}, nil
		}
		if _, err := tx.Exec(ctx,
			`UPDATE transfers
			 SET status = $2, settled_at = now(), failure_reason = '', failure_message = '',
			     uncertain = false, next_attempt_at = NULL, updated_at = now()
			 WHERE id = $1`,
			transferID, StatusSuccess); err != nil {
			return nil, fmt.Errorf("transfers: settle from webhook: %w", err)
		}
		if err := postSettlement(ctx, tx, transfer); err != nil {
			return nil, err
		}
		if err := enqueueReceipt(ctx, tx, transfer); err != nil {
			return nil, err
		}
		transfer.Status = StatusSuccess
		return &WebhookOutcome{State: WebhookApplied, Transfer: transfer}, nil

	case EventTransferFailed:
		if err := s.applyWebhookFailure(ctx, tx, transfer); err != nil {
			return nil, err
		}
		return &WebhookOutcome{State: WebhookApplied, Transfer: transfer}, nil

	case EventTransferReversed:
		// The bank sent the money back. Whatever PaySplit posted for this
		// Transfer is undone and the User is owed it again.
		if err := reverseCampaign(ctx, tx, transfer); err != nil {
			return nil, err
		}
		if err := markFailed(ctx, tx, transfer, ReasonReversed,
			"The bank reversed this transfer. The money is back in your Salary Account."); err != nil {
			return nil, err
		}
		return &WebhookOutcome{State: WebhookApplied, Transfer: transfer}, nil
	}
	return &WebhookOutcome{State: WebhookUnknown, Transfer: transfer}, nil
}

// applyWebhookFailure stops a Transfer the provider reported as failed. Money
// that was never settled goes back to the Salary Account; money already posted
// as settled is undone by the reversal instead.
//
// The stored FailureReason is not used to classify this event: it may carry a
// prior attempt's transient reason ("request timed out") rather than the
// provider's actual reason for this terminal failure, which would cause a
// retryable classification and skip the notification. The webhook event itself
// is a terminal answer from the provider, so we classify it as a terminal
// rejection unconditionally.
func (s *Store) applyWebhookFailure(ctx context.Context, tx pgx.Tx, transfer *Transfer) error {
	if err := reverseCampaign(ctx, tx, transfer); err != nil {
		return err
	}
	reason, message := ReasonRejected,
		"The bank could not complete this transfer. Check the beneficiary's details and retry."
	if err := markFailed(ctx, tx, transfer, reason, message); err != nil {
		return err
	}
	return notifications.Enqueue(ctx, tx, notifications.EnqueueInput{
		EventKey: notifications.EventTransferFailed, UserID: transfer.UserID,
		Title: "Transfer failed", Body: "Your transfer could not be completed. Check the beneficiary's details and try again.",
		OccurrenceID: transfer.ID + ":" + strconv.Itoa(transfer.Campaign),
	})
}

// markFailed stops a Transfer inside the caller's transaction.
func markFailed(ctx context.Context, tx pgx.Tx, transfer *Transfer, reason, message string) error {
	if _, err := tx.Exec(ctx,
		`UPDATE transfers
		 SET status = $2, failure_reason = $3, failure_message = $4,
		     uncertain = false, next_attempt_at = NULL, updated_at = now()
		 WHERE id = $1`,
		transfer.ID, StatusFailed, reason, message); err != nil {
		return fmt.Errorf("transfers: mark failed: %w", err)
	}
	transfer.Status = StatusFailed
	transfer.FailureReason = reason
	transfer.FailureMessage = message
	return nil
}

// reverseCampaign undoes what the current campaign posted and nothing more. It
// decides from the campaign's own Journal Entries rather than from the Transfer's
// status, because a Transfer can be marked success and then reversed, or sit in
// processing while the bank has already taken the money back; guessing from
// status either double-posts money or leaves the User unpaid.
func reverseCampaign(ctx context.Context, tx pgx.Tx, transfer *Transfer) error {
	settled, err := campaignPosted(ctx, tx, settlementReference(transfer.ID, transfer.Campaign))
	if err != nil {
		return err
	}
	if settled {
		if err := postSettlementReversal(ctx, tx, transfer); err != nil {
			return err
		}
		// The settlement moved the money out of TRANSFERS_PAYABLE, so the reversal
		// goes back to the User from there rather than crediting the liability
		// account a second time.
		return nil
	}
	initiated, err := campaignPosted(ctx, tx, initiationReference(transfer.ID, transfer.Campaign))
	if err != nil {
		return err
	}
	if !initiated {
		// Nothing was ever committed for this campaign, so there is nothing to
		// give back.
		return nil
	}
	return postReversal(ctx, tx, transfer)
}

// campaignPosted reports whether the campaign's Journal Entry is already on the
// books, which is what makes a reversal idempotent across retries.
func campaignPosted(ctx context.Context, tx pgx.Tx, reference string) (bool, error) {
	var posted bool
	err := tx.QueryRow(ctx,
		`SELECT true FROM journal_entries WHERE reference = $1`, reference).Scan(&posted)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("transfers: look up journal entry: %w", err)
	}
	return posted, nil
}

// amountMismatch reports whether a callback disagrees with the amount PaySplit
// committed.
func amountMismatch(transfer *Transfer, event provider.PaymentEvent) (bool, string) {
	if event.AmountMinor <= 0 || event.AmountMinor == transfer.AmountMinor {
		return false, ""
	}
	return true, fmt.Sprintf("provider settled %d minor", event.AmountMinor)
}

// IsTransferEvent reports whether a provider event moves a Transfer.
func IsTransferEvent(eventType string) bool {
	switch eventType {
	case EventTransferSuccess, EventTransferFailed, EventTransferReversed:
		return true
	}
	return false
}
