// Package transfers implements the Transfer state machine: the money a
// Beneficiary Allocation commits leaves the User's Salary Account and waits in
// TRANSFERS_PAYABLE until the payment provider settles it, reverses it, or the
// Transfer fails and the money goes back (issue 12, spec §9 and §10).
//
// A Transfer is handed to the PaymentProvider exactly once, under a provider
// reference generated when the Transfer is recorded and reused on every retry,
// so a retry, a replayed webhook, or a crash can never pay twice.
package transfers

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/beneficiaries"
	"github.com/FREE-TECH01/Paysplit-app/internal/dblock"
	"github.com/FREE-TECH01/Paysplit-app/internal/id"
	"github.com/FREE-TECH01/Paysplit-app/internal/ledger"
	"github.com/FREE-TECH01/Paysplit-app/internal/notifications"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/splitstate"
)

// TransfersPayableAccount is the liability account holding committed money
// that has not settled yet (spec §9).
const TransfersPayableAccount = "TRANSFERS_PAYABLE"

// ProviderSettlementAccount is the asset account the provider owes and pays
// through (spec §9).
const ProviderSettlementAccount = "PROVIDER_SETTLEMENT"

// Provider is the payment adapter name Transfer references are issued under.
const Provider = "paystack"

// Transfer Status values (spec §2 and §10).
const (
	StatusPending    = "pending"
	StatusProcessing = "processing"
	StatusSuccess    = "success"
	StatusFailed     = "failed"
	StatusRetrying   = "retrying"
)

// MaxAttempts is the automatic retry ceiling (spec §10).
const MaxAttempts = 5

// backoff is the wait before retry n, indexed from one (spec §10: 1 minute,
// 5 minutes, 15 minutes, 1 hour, and an hour for every retry after that).
var backoff = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour}

// Sentinel errors.
var (
	// ErrNotFound reports a Transfer the caller cannot see.
	ErrNotFound = errors.New("transfers: transfer not found")
	// ErrNotRetryable reports a Transfer whose state does not allow another
	// attempt, such as one that already settled.
	ErrNotRetryable = errors.New("transfers: transfer is not retryable")
)

func salaryAccountName(userID string) string { return "SALARY_ACCOUNT:" + userID }

// providerReference derives the reference a Transfer is known to the provider
// by. It is generated once, when the Transfer is recorded, and reused on every
// retry so the provider can deduplicate an attempt it may already have taken.
func providerReference(transferID string) string { return "payplit-" + transferID }

// Ledger references are derived from the business event and carry the
// identifier that makes a replay detectable. A manual retry starts a new
// campaign, so the initiation and reversal of each campaign post under their
// own reference while the settlement stays one event per Transfer.
func initiationReference(transferID string, campaign int) string {
	return "transfer-initiated:" + transferID + ":" + strconv.Itoa(campaign)
}

func reversalReference(transferID string, campaign int) string {
	return "transfer-failed:" + transferID + ":" + strconv.Itoa(campaign)
}

// A settlement belongs to the campaign that carried it, so a Transfer the bank
// reversed and the User then retried settles again under its own reference
// rather than colliding with the one already posted.
func settlementReference(transferID string, campaign int) string {
	return "transfer-settled:" + transferID + ":" + strconv.Itoa(campaign)
}

func settlementReversalReference(transferID string, campaign int) string {
	return "transfer-settled-reversed:" + transferID + ":" + strconv.Itoa(campaign)
}

// Store runs Transfers over a pool and a payment provider.
type Store struct {
	pool          *pgxpool.Pool
	provider      provider.PaymentProvider
	beneficiaries *beneficiaries.Store
}

// NewStore builds a Store. The payment provider moves the money; the
// beneficiary store supplies the payout details it needs.
func NewStore(pool *pgxpool.Pool, payment provider.PaymentProvider, beneficiaryStore *beneficiaries.Store) *Store {
	return &Store{pool: pool, provider: payment, beneficiaries: beneficiaryStore}
}

// Transfer is one external payment attempt to a Beneficiary.
type Transfer struct {
	ID                string
	AllocationID      string
	UserID            string
	BeneficiaryID     string
	SalaryPaymentID   string
	AmountMinor       int64
	Currency          string
	Status            string
	ProviderReference string
	FailureReason     string
	FailureMessage    string
	// Attempts is how many times the current campaign has been tried; Campaign
	// counts the campaigns, so a manual retry gets a fresh budget of attempts.
	Attempts      int
	Campaign      int
	Uncertain     bool
	NextAttemptAt *time.Time
	InitiatedAt   *time.Time
	SettledAt     *time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// IsTerminal reports whether a Transfer can no longer move on its own. A
// terminal Transfer needs a manual retry after the User acts on the reason.
func (t *Transfer) IsTerminal() bool {
	return t.Status == StatusSuccess || t.Status == StatusFailed
}

// Initiation is the Split Engine's hand-off: one funded Beneficiary Allocation
// becoming one Transfer.
type Initiation struct {
	AllocationID    string
	UserID          string
	BeneficiaryID   string
	SalaryPaymentID string
	AmountMinor     int64
	Currency        string
}

// RecordInitiation writes the Transfer and posts the initiation move inside
// the caller's transaction, so a Beneficiary Allocation and the money leaving
// the Salary Account commit together or not at all. The provider reference is
// generated here, once, and never changes.
func RecordInitiation(ctx context.Context, tx pgx.Tx, in Initiation) (*Transfer, error) {
	if in.AmountMinor <= 0 {
		return nil, fmt.Errorf("transfers: a transfer amount must be positive")
	}
	if in.AllocationID == "" || in.UserID == "" || in.BeneficiaryID == "" {
		return nil, fmt.Errorf("transfers: allocation, user, and beneficiary are required")
	}

	transferID, err := id.New("tr_")
	if err != nil {
		return nil, fmt.Errorf("transfers: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO transfers
		 (id, allocation_id, user_id, beneficiary_id, salary_payment_id,
		  amount_minor, currency, status, provider_reference)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		transferID, in.AllocationID, in.UserID, in.BeneficiaryID, in.SalaryPaymentID,
		in.AmountMinor, in.Currency, StatusPending, providerReference(transferID)); err != nil {
		return nil, fmt.Errorf("transfers: insert transfer: %w", err)
	}

	transfer := &Transfer{
		ID:          transferID,
		UserID:      in.UserID,
		AmountMinor: in.AmountMinor,
	}
	if err := postInitiation(ctx, tx, transfer); err != nil {
		return nil, err
	}
	return load(ctx, tx, transferID)
}

// Initiate hands one Transfer to the payment provider and applies the answer.
// It is safe to call again: a Transfer that already settled is returned
// untouched, so a repeated hand-off can never pay twice.
func (s *Store) Initiate(ctx context.Context, transferID string) (*Transfer, error) {
	return s.InitiateAt(ctx, transferID, time.Now())
}

// InitiateAt is Initiate with the moment the attempt is made stated explicitly,
// so the backoff a failed attempt schedules is the one the spec describes
// rather than one measured against a wall clock the caller cannot see.
func (s *Store) InitiateAt(ctx context.Context, transferID string, now time.Time) (*Transfer, error) {
	transfer, err := s.Get(ctx, transferID)
	if err != nil {
		return nil, err
	}
	if transfer.IsTerminal() {
		return transfer, nil
	}
	if transfer.Status == StatusRetrying && transfer.Attempts >= MaxAttempts {
		// The automatic schedule for this campaign is spent. The money goes
		// back and the User decides whether to try again (spec §10).
		_, message, _, _ := classify(errors.New(ReasonAttemptsExhausted))
		return s.fail(ctx, transfer, ReasonAttemptsExhausted, message)
	}
	if transfer.Uncertain {
		// The last attempt went out and the provider never confirmed it. Asking
		// again is how a payment lands twice, so the provider's own record is
		// checked first (spec §10).
		settled, again, err := s.reconcileBeforeRetry(ctx, transfer, now)
		if err != nil {
			return nil, err
		}
		if settled != nil {
			return settled, nil
		}
		if !again {
			return transfer, nil
		}
	}
	claimed, err := s.claimAttempt(ctx, transfer.ID)
	if err != nil {
		return nil, err
	}
	if !claimed {
		return s.Get(ctx, transferID)
	}

	details, err := s.beneficiaries.PayoutDetails(ctx, transfer.UserID, transfer.BeneficiaryID)
	fmt.Println("DEBUG PayoutDetails err=", err)
	if err != nil {
		// A Beneficiary that is gone or unreadable cannot be paid. That is a
		// terminal failure the User has to act on, not something to retry.
		_, message, _, _ := classify(errors.New(ReasonBeneficiaryUnavailable))
		return s.fail(ctx, transfer, ReasonBeneficiaryUnavailable, message)
	}

	result, callErr := s.provider.InitiateTransfer(ctx, provider.TransferRequest{
		Reference:     transfer.ProviderReference,
		AmountMinor:   transfer.AmountMinor,
		Currency:      transfer.Currency,
		AccountNumber: details.AccountNumber,
		BankCode:      details.BankCode,
		AccountName:   details.AccountName,
		Narration:     details.Narration,
		RecipientCode: details.RecipientCode,
	})
	// Cache a newly created recipient code on the Beneficiary row so later
	// transfers reuse it instead of creating another provider recipient. A cache
	// failure must not fail a transfer that just succeeded.
	if callErr == nil && result.RecipientCode != "" && details.RecipientCode == "" {
		_ = s.beneficiaries.RecordRecipientCode(ctx, transfer.UserID, transfer.BeneficiaryID, result.RecipientCode)
	}

	if callErr == nil {
		switch result.Status {
		case provider.TransferSuccess:
			return s.settle(ctx, transfer.ID)
		case provider.TransferPending, provider.TransferProcessing:
			// The provider took the transfer and has not finished it. PaySplit
			// waits: the callback settles it and Reconciliation polls it.
			return s.Get(ctx, transfer.ID)
		}
	}

	// A provider answer that is not a settlement is a failure: the reason it
	// carried decides whether PaySplit may try again on its own.
	cause := callErr
	if cause == nil {
		cause = errors.New(result.FailureReason)
	}
	reason, message, retryable, uncertain := classify(cause)
	if !retryable {
		return s.fail(ctx, transfer, reason, message)
	}
	return s.scheduleRetry(ctx, transfer, reason, message, uncertain, transfer.Attempts+1, now)
}

// ManualRetry runs a Transfer that failed for good one more time, after the
// User has acted on the reason. It starts a new campaign of attempts and goes
// out under the same provider reference, so it can never become a second
// payment to the same beneficiary.
func (s *Store) ManualRetry(ctx context.Context, userID, transferID string) (*Transfer, error) {
	transfer, err := s.Get(ctx, transferID)
	if err != nil {
		return nil, err
	}
	if transfer.UserID != userID {
		// Another User's Transfer does not exist as far as this one is concerned.
		return nil, ErrNotFound
	}
	if transfer.Status != StatusFailed {
		return nil, fmt.Errorf("%w: a %s transfer is not retryable", ErrNotRetryable, transfer.Status)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("transfers: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	locked, err := lock(ctx, tx, transferID)
	if err != nil {
		return nil, err
	}
	if locked.Status != StatusFailed {
		return nil, fmt.Errorf("%w: a %s transfer is not retryable", ErrNotRetryable, locked.Status)
	}

	campaign := locked.Campaign + 1
	if _, err := tx.Exec(ctx,
		`UPDATE transfers
		 SET status = $2, attempts = 0, campaign = $3, failure_reason = '', failure_message = '',
		     uncertain = false, next_attempt_at = now(), updated_at = now()
		 WHERE id = $1`,
		transferID, StatusPending, campaign); err != nil {
		return nil, fmt.Errorf("transfers: start retry campaign: %w", err)
	}

	// The money left the Salary Account again for this campaign, so it is
	// committed once more before the provider is asked.
	reopened := &Transfer{ID: locked.ID, UserID: locked.UserID, AmountMinor: locked.AmountMinor}
	if err := postInitiationCampaign(ctx, tx, reopened, campaign); err != nil {
		return nil, err
	}
	// The run is in flight again: its Allocation is retrying, so the Split
	// Execution reports pending until this campaign settles (spec §8).
	if err := splitstate.RecordAllocation(ctx, tx, locked.AllocationID, splitstate.AllocationRetrying); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("transfers: commit retry campaign: %w", err)
	}
	return s.Initiate(ctx, transferID)
}

// Get returns one Transfer by ID.
func (s *Store) Get(ctx context.Context, transferID string) (*Transfer, error) {
	return load(ctx, s.pool, transferID)
}

// GetForUser returns one Transfer owned by the calling User. A Transfer that
// belongs to someone else does not exist as far as this call is concerned, so
// the answer is the same as a missing one.
func (s *Store) GetForUser(ctx context.Context, userID, transferID string) (*Transfer, error) {
	transfer := &Transfer{}
	err := s.pool.QueryRow(ctx,
		`SELECT id, allocation_id, user_id, beneficiary_id, salary_payment_id,
		        amount_minor, currency, status, provider_reference,
		        failure_reason, failure_message, attempts, campaign, uncertain,
		        next_attempt_at, initiated_at, settled_at, created_at, updated_at
		 FROM transfers WHERE id = $1 AND user_id = $2`,
		transferID, userID).Scan(&transfer.ID, &transfer.AllocationID, &transfer.UserID,
		&transfer.BeneficiaryID, &transfer.SalaryPaymentID, &transfer.AmountMinor,
		&transfer.Currency, &transfer.Status, &transfer.ProviderReference,
		&transfer.FailureReason, &transfer.FailureMessage, &transfer.Attempts,
		&transfer.Campaign, &transfer.Uncertain, &transfer.NextAttemptAt, &transfer.InitiatedAt,
		&transfer.SettledAt, &transfer.CreatedAt, &transfer.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("transfers: load transfer for user: %w", err)
	}
	return transfer, nil
}

// claimAttempt moves a Transfer into processing and records that the provider
// is about to be asked. It is the only door into an attempt: the update is
// conditional on the states an attempt may start from and reports whether it
// claimed the row, so a retry sweep racing a manual retry, or two scheduler
// workers racing each other, leaves one of them with nothing to send. It
// commits before the provider call so a crash mid-call leaves a Transfer
// Reconciliation can find, rather than one that looks never sent.
func (s *Store) claimAttempt(ctx context.Context, transferID string) (bool, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE transfers
		 SET status = $2, attempts = attempts + 1, initiated_at = COALESCE(initiated_at, now()), updated_at = now()
		 WHERE id = $1 AND status IN ($3, $4)`,
		transferID, StatusProcessing, StatusPending, StatusRetrying)
	if err != nil {
		return false, fmt.Errorf("transfers: claim attempt: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// settle marks a Transfer successful and moves its committed money out of
// TRANSFERS_PAYABLE (spec §9). The ledger reference is derived from the
// Transfer, so a replayed settlement posts once.
func (s *Store) settle(ctx context.Context, transferID string) (*Transfer, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("transfers: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	transfer, err := lock(ctx, tx, transferID)
	if err != nil {
		return nil, err
	}
	if transfer.Status == StatusSuccess {
		return transfer, nil
	}
	if err := settleInTx(ctx, tx, transfer); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("transfers: commit settlement: %w", err)
	}
	return s.Get(ctx, transferID)
}

// settleInTx applies one settlement inside the caller's transaction. Both the
// provider-call path and the webhook path use it, so the Transfer, its money,
// its Allocation, and the receipt can never drift apart.
func settleInTx(ctx context.Context, tx pgx.Tx, transfer *Transfer) error {
	if _, err := tx.Exec(ctx,
		`UPDATE transfers
		 SET status = $2, settled_at = now(), failure_reason = '', failure_message = '',
		     uncertain = false, next_attempt_at = NULL, updated_at = now()
		 WHERE id = $1`,
		transfer.ID, StatusSuccess); err != nil {
		return fmt.Errorf("transfers: settle: %w", err)
	}
	if err := postSettlement(ctx, tx, transfer); err != nil {
		return err
	}
	if err := splitstate.RecordAllocation(ctx, tx, transfer.AllocationID, splitstate.AllocationSuccess); err != nil {
		return err
	}
	if err := enqueueReceipt(ctx, tx, transfer); err != nil {
		return err
	}
	transfer.Status = StatusSuccess
	return nil
}

// enqueueReceipt writes the matrix's receipt per disbursement in the same
// transaction as the settlement (spec §13). The Transfer campaign is the
// occurrence: a redelivery finds its row already written, while a retry after a
// reversal is a new disbursement with its own receipt (story 98).
func enqueueReceipt(ctx context.Context, tx pgx.Tx, transfer *Transfer) error {
	return notifications.Enqueue(ctx, tx, notifications.EnqueueInput{
		EventKey:     notifications.EventDisbursementReceipt,
		UserID:       transfer.UserID,
		Title:        "Transfer receipt",
		Body:         "Your transfer completed successfully. Your receipt is available in your transaction history.",
		OccurrenceID: transfer.occurrenceID(),
	})
}

// occurrenceID is the deduplication unit of one Transfer campaign. A redelivery
// keeps the same key; a manual retry after a reversal is a new campaign and
// therefore a new disbursement.
func (t *Transfer) occurrenceID() string {
	return t.ID + ":" + strconv.Itoa(t.Campaign)
}

// reconcileBeforeRetry asks the provider what became of an attempt whose
// outcome PaySplit never confirmed. It returns the Transfer's new state when
// the provider has an answer for it, and whether another attempt may be made.
func (s *Store) reconcileBeforeRetry(ctx context.Context, transfer *Transfer, now time.Time) (*Transfer, bool, error) {
	result, err := s.provider.LookupTransfer(ctx, transfer.ProviderReference)
	if err != nil {
		if errors.Is(err, provider.ErrTransferNotFound) {
			// The provider has no record, so the attempt never reached it and
			// paying again is the safe move.
			return nil, true, nil
		}
		// Still unreachable: wait for the next sweep rather than risk a second
		// payment on a guess.
		parked, scheduleErr := s.scheduleRetry(ctx, transfer, transfer.FailureReason,
			transfer.FailureMessage, true, transfer.Attempts+1, now)
		return parked, false, scheduleErr
	}

	switch result.Status {
	case provider.TransferSuccess:
		settled, settleErr := s.settle(ctx, transfer.ID)
		return settled, false, settleErr
	case provider.TransferFailed:
		reason, message, _, _ := classify(errors.New(result.FailureReason))
		failed, failErr := s.fail(ctx, transfer, reason, message)
		return failed, false, failErr
	}
	// The provider still holds it: leave it in flight and look again later.
	return transfer, false, nil
}

// RetryDue claims the Transfers whose next attempt is due and runs them. It is
// the unit of work the scheduler drives once a minute (spec §15); claims are
// taken with FOR UPDATE SKIP LOCKED so two workers never attempt the same
// Transfer, and every attempt goes out under the Transfer's existing provider
// reference, so a retry can never become a second payment.
func (s *Store) RetryDue(ctx context.Context, now time.Time, limit int) ([]*Transfer, error) {
	if limit <= 0 {
		limit = 50
	}
	ids, err := s.claimDue(ctx, now, limit)
	if err != nil {
		return nil, err
	}

	ran := make([]*Transfer, 0, len(ids))
	for _, transferID := range ids {
		transfer, err := s.InitiateAt(ctx, transferID, now)
		if err != nil {
			// A Transfer that could not be attempted is put back in the queue
			// rather than dropped: its money is still committed.
			if rescheduleErr := s.reschedule(ctx, transferID, now); rescheduleErr != nil {
				return nil, rescheduleErr
			}
			return nil, err
		}
		ran = append(ran, transfer)
	}
	return ran, nil
}

// claimDue takes the Transfers that are due for an attempt and clears their
// schedule, so a second worker does not pick up the same row.
func (s *Store) claimDue(ctx context.Context, now time.Time, limit int) ([]string, error) {
	rows, err := s.pool.Query(ctx,
		`WITH due AS (
			SELECT id FROM transfers
			WHERE status IN ($3, $4)
			  AND next_attempt_at IS NOT NULL AND next_attempt_at <= $1
			ORDER BY next_attempt_at NULLS FIRST, created_at, id
			FOR UPDATE SKIP LOCKED
			LIMIT $2
		)
		-- The row leaves the schedule it was claimed from, so the predicate above
		-- cannot hand the same Transfer to a second worker.
		UPDATE transfers t
		SET next_attempt_at = NULL, updated_at = now()
		FROM due WHERE t.id = due.id
		RETURNING t.id`,
		now, limit, StatusPending, StatusRetrying)
	if err != nil {
		return nil, fmt.Errorf("transfers: claim due transfers: %w", err)
	}
	defer rows.Close()

	ids := []string{}
	for rows.Next() {
		var transferID string
		if err := rows.Scan(&transferID); err != nil {
			return nil, fmt.Errorf("transfers: scan due transfer: %w", err)
		}
		ids = append(ids, transferID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("transfers: due transfers: %w", err)
	}
	return ids, nil
}

// reschedule puts a Transfer back in the retry queue after an attempt that
// could not be recorded.
func (s *Store) reschedule(ctx context.Context, transferID string, now time.Time) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE transfers SET next_attempt_at = $2, updated_at = now() WHERE id = $1`,
		transferID, now.Add(time.Minute))
	return err
}

// scheduleRetry parks a Transfer for another automatic attempt. The money stays
// committed in TRANSFERS_PAYABLE: the provider may still settle an attempt it
// has not reported on, so the money only goes back when the Transfer fails for
// good.
func (s *Store) scheduleRetry(ctx context.Context, transfer *Transfer, reason, message string, uncertain bool, attemptNumber int, now time.Time) (*Transfer, error) {
	if _, err := s.pool.Exec(ctx,
		`UPDATE transfers
		 SET status = $2, failure_reason = $3, failure_message = $4, uncertain = $5,
		     next_attempt_at = $6, updated_at = now()
		 WHERE id = $1`,
		transfer.ID, StatusRetrying, reason, message, uncertain,
		now.Add(delayFor(attemptNumber))); err != nil {
		return nil, fmt.Errorf("transfers: schedule retry: %w", err)
	}
	return s.Get(ctx, transfer.ID)
}

// delayFor is the wait before retry n, counted from one: the first retry waits
// a minute, the second five minutes, the third a quarter of an hour, and every
// retry after that an hour (spec §10).
func delayFor(attemptNumber int) time.Duration {
	if attemptNumber < 1 {
		attemptNumber = 1
	}
	if attemptNumber-1 >= len(backoff) {
		return backoff[len(backoff)-1]
	}
	return backoff[attemptNumber-1]
}

// fail stops a Transfer for good with a normalized reason and the message the
// User is shown, and returns its committed money to the Salary Account
// (spec §9: TRANSFERS_PAYABLE is credited back to SALARY_ACCOUNT). The money
// stays committed while a Transfer is merely retrying: only a failure that will
// not be attempted again gives it back.
func (s *Store) fail(ctx context.Context, transfer *Transfer, reason, message string) (*Transfer, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("transfers: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	locked, err := lock(ctx, tx, transfer.ID)
	if err != nil {
		return nil, err
	}
	if locked.Status == StatusFailed {
		return locked, nil
	}
	if err := markFailed(ctx, tx, locked, reason, message); err != nil {
		return nil, err
	}
	if err := postReversal(ctx, tx, locked); err != nil {
		return nil, err
	}
	if err := notifications.Enqueue(ctx, tx, notifications.EnqueueInput{
		EventKey: notifications.EventTransferFailed, UserID: locked.UserID,
		Title: "Transfer failed", Body: "Your transfer could not be completed. Check the beneficiary's details and try again.",
		OccurrenceID: locked.occurrenceID(),
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("transfers: commit failure: %w", err)
	}
	return s.Get(ctx, transfer.ID)
}

// rowQuerier is the part of a pool and a transaction that reading a Transfer
// needs.
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// load reads one Transfer inside a transaction or over the pool.
func load(ctx context.Context, q rowQuerier, transferID string) (*Transfer, error) {
	transfer := &Transfer{}
	var nextAttemptAt, initiatedAt, settledAt *time.Time
	err := q.QueryRow(ctx,
		`SELECT id, allocation_id, user_id, beneficiary_id, salary_payment_id,
		        amount_minor, currency, status, provider_reference,
		        failure_reason, failure_message, attempts, campaign, uncertain,
		        next_attempt_at, initiated_at, settled_at, created_at, updated_at
		 FROM transfers WHERE id = $1`,
		transferID).Scan(&transfer.ID, &transfer.AllocationID, &transfer.UserID,
		&transfer.BeneficiaryID, &transfer.SalaryPaymentID, &transfer.AmountMinor,
		&transfer.Currency, &transfer.Status, &transfer.ProviderReference,
		&transfer.FailureReason, &transfer.FailureMessage, &transfer.Attempts,
		&transfer.Campaign, &transfer.Uncertain, &nextAttemptAt, &initiatedAt,
		&settledAt, &transfer.CreatedAt, &transfer.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("transfers: load transfer: %w", err)
	}
	transfer.NextAttemptAt = nextAttemptAt
	transfer.InitiatedAt = initiatedAt
	transfer.SettledAt = settledAt
	return transfer, nil
}

// lock reads one Transfer for update, so concurrent webhook deliveries and
// retry sweeps cannot both settle it.
func lock(ctx context.Context, tx pgx.Tx, transferID string) (*Transfer, error) {
	key, err := dblock.Key("transfer", transferID)
	if err != nil {
		return nil, fmt.Errorf("transfers: lock key: %w", err)
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, key); err != nil {
		return nil, fmt.Errorf("transfers: lock transfer: %w", err)
	}
	return load(ctx, tx, transferID)
}

// postInitiation commits a Transfer's money out of the Salary Account into
// TRANSFERS_PAYABLE (spec §9).
func postInitiation(ctx context.Context, tx pgx.Tx, transfer *Transfer) error {
	return postInitiationCampaign(ctx, tx, transfer, 0)
}

func postInitiationCampaign(ctx context.Context, tx pgx.Tx, transfer *Transfer, campaign int) error {
	posted, err := campaignPosted(ctx, tx, initiationReference(transfer.ID, campaign))
	if err != nil {
		return err
	}
	if posted {
		return nil
	}
	return ledger.PostIn(ctx, tx, ledger.Entry{
		Reference:   initiationReference(transfer.ID, campaign),
		Description: "transfer initiated",
		Postings: []ledger.Posting{
			{Account: salaryAccountName(transfer.UserID), Direction: ledger.Debit, AmountMinor: transfer.AmountMinor},
			{Account: TransfersPayableAccount, Direction: ledger.Credit, AmountMinor: transfer.AmountMinor},
		},
	})
}

// postSettlement moves committed money out of TRANSFERS_PAYABLE and into the
// provider's settlement account (spec §9).
func postSettlement(ctx context.Context, tx pgx.Tx, transfer *Transfer) error {
	posted, err := campaignPosted(ctx, tx, settlementReference(transfer.ID, transfer.Campaign))
	if err != nil {
		return err
	}
	if posted {
		return nil
	}
	return ledger.PostIn(ctx, tx, ledger.Entry{
		Reference:   settlementReference(transfer.ID, transfer.Campaign),
		Description: "transfer settled",
		Postings: []ledger.Posting{
			{Account: TransfersPayableAccount, Direction: ledger.Debit, AmountMinor: transfer.AmountMinor},
			{Account: ProviderSettlementAccount, Direction: ledger.Credit, AmountMinor: transfer.AmountMinor},
		},
	})
}

// postReversal returns committed money to the User's Salary Account (spec §9).
func postReversal(ctx context.Context, tx pgx.Tx, transfer *Transfer) error {
	posted, err := campaignPosted(ctx, tx, reversalReference(transfer.ID, transfer.Campaign))
	if err != nil {
		return err
	}
	if posted {
		return nil
	}
	return ledger.PostIn(ctx, tx, ledger.Entry{
		Reference:   reversalReference(transfer.ID, transfer.Campaign),
		Description: "transfer failed",
		Postings: []ledger.Posting{
			{Account: TransfersPayableAccount, Direction: ledger.Debit, AmountMinor: transfer.AmountMinor},
			{Account: salaryAccountName(transfer.UserID), Direction: ledger.Credit, AmountMinor: transfer.AmountMinor},
		},
	})
}

// postSettlementReversal undoes a settlement the provider took back.
func postSettlementReversal(ctx context.Context, tx pgx.Tx, transfer *Transfer) error {
	if transfer.Status != StatusSuccess {
		// Nothing was ever posted as settled, so there is nothing to undo.
		return nil
	}
	posted, err := campaignPosted(ctx, tx, settlementReversalReference(transfer.ID, transfer.Campaign))
	if err != nil {
		return err
	}
	if posted {
		// Already reversed: keep the replay idempotent.
		return nil
	}
	return ledger.PostIn(ctx, tx, ledger.Entry{
		Reference:   settlementReversalReference(transfer.ID, transfer.Campaign),
		Description: "transfer settlement reversed",
		Postings: []ledger.Posting{
			{Account: ProviderSettlementAccount, Direction: ledger.Debit, AmountMinor: transfer.AmountMinor},
			{Account: salaryAccountName(transfer.UserID), Direction: ledger.Credit, AmountMinor: transfer.AmountMinor},
		},
	})
}
