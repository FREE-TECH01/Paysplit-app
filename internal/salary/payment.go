package salary

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/id"
	"github.com/FREE-TECH01/Paysplit-app/internal/ledger"
	"github.com/FREE-TECH01/Paysplit-app/internal/notifications"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
)

// ProviderPayment is the provider that issues Salary Payments in v1.
const ProviderPayment = "paystack"

// Currency is the money a Salary Account is credited in.
const Currency = "NGN"

// Sentinel errors.
var (
	// ErrDuplicateReceipt reports a credit already recorded for this provider
	// reference or event. The Salary Payment is the idempotency unit (ADR 0003).
	ErrDuplicateReceipt = errors.New("salary: receipt already recorded")
	// ErrUnknownDestination reports a provider payment that cannot be attributed
	// to a User's Salary Account.
	ErrUnknownDestination = errors.New("salary: credit destination does not match a salary account")
)

// SalaryPayment is one confirmed salary credit. Amounts reconcile: allocated
// plus remaining always equals the amount credited.
type SalaryPayment struct {
	ID                string
	UserID            string
	Provider          string
	ProviderReference string
	PayCycle          string
	AmountMinor       int64
	AllocatedMinor    int64
	RemainingMinor    int64
	Currency          string
	OccurredAt        time.Time
}

// PaymentByProviderReference returns the Salary Payment recorded for one
// provider reference. It lets the webhook retry the automatic Split Execution
// after a replayed delivery without recording the payment twice.
func (s *Store) PaymentByProviderReference(ctx context.Context, provider, providerReference string) (*SalaryPayment, error) {
	payment := &SalaryPayment{}
	err := s.pool.QueryRow(ctx,
		`SELECT id, user_id, provider, provider_reference, pay_cycle,
		        amount_minor, allocated_minor, remaining_minor, currency, occurred_at
		 FROM salary_payments WHERE provider = $1 AND provider_reference = $2`,
		provider, providerReference).Scan(
		&payment.ID, &payment.UserID, &payment.Provider, &payment.ProviderReference,
		&payment.PayCycle, &payment.AmountMinor, &payment.AllocatedMinor,
		&payment.RemainingMinor, &payment.Currency, &payment.OccurredAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("salary: no payment recorded for reference %q", providerReference)
	}
	if err != nil {
		return nil, fmt.Errorf("salary: payment lookup: %w", err)
	}
	return payment, nil
}

// SalaryReceiptForEvent attributes a provider payment to the user whose Salary
// Account received it and records it. It deduplicates on both the provider event
// and the provider reference, so a redelivery never records twice.
func (s *Store) SalaryReceiptForEvent(ctx context.Context, event provider.PaymentEvent) (*SalaryPayment, error) {
	account, err := s.byAccountNumber(ctx, event.Destination)
	if err != nil {
		return nil, err
	}
	return s.RecordSalaryReceipt(ctx, account, event)
}

// RecordSalaryReceipt records a salary receipt into the user's Salary Account:
// it writes one Salary Payment keyed by provider and provider reference, claims
// the provider event, and posts the salary-receipt Journal Entry, all in one
// transaction. A redelivery is refused without recording twice.
func (s *Store) RecordSalaryReceipt(ctx context.Context, account *Account, event provider.PaymentEvent) (*SalaryPayment, error) {
	if account == nil {
		return nil, fmt.Errorf("%w: a salary account is required", ErrValidation)
	}
	if account.Status != string(provider.SalaryAccountActive) {
		return nil, fmt.Errorf("%w: the salary account is not active", ErrValidation)
	}
	if event.EventID == "" {
		return nil, fmt.Errorf("%w: a provider event ID is required", ErrValidation)
	}
	if event.Reference == "" {
		return nil, fmt.Errorf("%w: a provider reference is required", ErrValidation)
	}
	if event.AmountMinor <= 0 {
		return nil, fmt.Errorf("%w: the payment amount must be positive", ErrValidation)
	}

	occurredAt := event.OccurredAt
	if occurredAt.IsZero() {
		occurredAt = time.Now().UTC()
	}
	currency := event.Currency
	if currency == "" {
		currency = Currency
	}
	return s.recordReceipt(ctx, account.UserID, event, occurredAt, currency)
}

// recordReceipt writes the Salary Payment, claims the provider event, and posts
// the ledger entry in one transaction.
func (s *Store) recordReceipt(ctx context.Context, userID string, event provider.PaymentEvent, occurredAt time.Time, currency string) (*SalaryPayment, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("salary: begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	paymentID, err := id.New("sp_")
	if err != nil {
		return nil, err
	}
	// The Salary Payment is the idempotency unit (ADR 0003), so the unique pair
	// of provider and provider reference is claimed by the insert itself. A
	// pre-read would let two concurrent deliveries of the same event both pass
	// it, and the loser would surface a raw constraint violation instead of a
	// duplicate the caller can acknowledge.
	tag, err := tx.Exec(ctx,
		`INSERT INTO salary_payments
		(id, user_id, provider, provider_reference, pay_cycle, amount_minor, allocated_minor, remaining_minor, currency, occurred_at)
		VALUES ($1, $2, $3, $4, $5, $6, 0, $6, $7, $8)
		ON CONFLICT (provider, provider_reference) DO NOTHING`,
		paymentID, userID, ProviderPayment, event.Reference,
		occurredAt.UTC().Format("2006-01"), event.AmountMinor, currency, occurredAt)
	if err != nil {
		return nil, fmt.Errorf("salary: record salary payment: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, fmt.Errorf("%w: provider reference %q is already recorded", ErrDuplicateReceipt, event.Reference)
	}

	// Claiming the provider event is what makes a redelivery a no-op even when it
	// arrives under a different provider reference.
	tag, err = tx.Exec(ctx,
		`INSERT INTO salary_payment_events (provider, event_id, salary_payment_id) VALUES ($1, $2, $3)
		ON CONFLICT (provider, event_id) DO NOTHING`, ProviderPayment, event.EventID, paymentID)
	if err != nil {
		return nil, fmt.Errorf("salary: claim provider event: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, fmt.Errorf("%w: provider event %q is already recorded", ErrDuplicateReceipt, event.EventID)
	}

	// The event matrix writes the salary-received notice and the
	// per-disbursement receipt in the same transaction as the payment, so
	// the outbox and the business event commit together (spec §13). The
	// salary payment is the occurrence: a redelivered webhook finds its
	// rows already written (story 98).
	if err := notifications.Enqueue(ctx, tx, notifications.EnqueueInput{
		EventKey: notifications.EventSalaryReceived, UserID: userID,
		Title: "Salary received", Body: "Your salary has arrived and your splits are running.",
		OccurrenceID: event.Reference,
	}); err != nil {
		return nil, err
	}
	if err := notifications.Enqueue(ctx, tx, notifications.EnqueueInput{
		EventKey: notifications.EventDisbursementReceipt, UserID: userID,
		Title: "Salary payment received", Body: "Your salary payment is confirmed. Your receipt is in your transaction history.",
		OccurrenceID: event.Reference,
	}); err != nil {
		return nil, err
	}

	// The salary receipt debits PROVIDER_SETTLEMENT and credits the user's Salary
	// Account (spec §9). The ledger reference is derived from the provider
	// reference so a replay cannot post twice.
	entry := ledger.Entry{
		Reference:   "salary-receipt:" + ProviderPayment + ":" + event.Reference,
		Description: "salary receipt",
		Postings: []ledger.Posting{
			{Account: "PROVIDER_SETTLEMENT", Direction: ledger.Debit, AmountMinor: event.AmountMinor},
			{Account: "SALARY_ACCOUNT:" + userID, Direction: ledger.Credit, AmountMinor: event.AmountMinor},
		},
	}
	if err := ledger.PostIn(ctx, tx, entry); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("salary: commit salary payment: %w", err)
	}
	return s.getPayment(ctx, paymentID)
}

// byAccountNumber finds the user whose Salary Account holds this account number.
func (s *Store) byAccountNumber(ctx context.Context, accountNumber string) (*Account, error) {
	if accountNumber == "" {
		return nil, fmt.Errorf("%w: the credit has no destination", ErrUnknownDestination)
	}
	rows, err := s.pool.Query(ctx,
		`SELECT user_id FROM salary_accounts WHERE account_number = $1 AND status = $2`,
		accountNumber, string(provider.SalaryAccountActive))
	if err != nil {
		return nil, fmt.Errorf("salary: find salary account: %w", err)
	}
	defer rows.Close()

	var userID string
	matches := 0
	for rows.Next() {
		if err := rows.Scan(&userID); err != nil {
			return nil, fmt.Errorf("salary: find salary account: %w", err)
		}
		matches++
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("salary: find salary account: %w", err)
	}
	switch matches {
	case 0:
		return nil, fmt.Errorf("%w: no active salary account holds this number", ErrUnknownDestination)
	case 1:
		return s.Get(ctx, userID)
	default:
		// Attributing to an arbitrary one would move money to the wrong User, so
		// an ambiguous number is refused rather than guessed.
		return nil, fmt.Errorf("%w: %d active salary accounts hold this number", ErrUnknownDestination, matches)
	}
}

func (s *Store) getPayment(ctx context.Context, paymentID string) (*SalaryPayment, error) {
	payment := &SalaryPayment{}
	err := s.pool.QueryRow(ctx,
		`SELECT id, user_id, provider, provider_reference, pay_cycle, amount_minor, allocated_minor, remaining_minor, currency, occurred_at
		 FROM salary_payments WHERE id = $1`, paymentID).
		Scan(&payment.ID, &payment.UserID, &payment.Provider, &payment.ProviderReference, &payment.PayCycle,
			&payment.AmountMinor, &payment.AllocatedMinor, &payment.RemainingMinor, &payment.Currency, &payment.OccurredAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("%w", ErrNotFound)
		}
		return nil, fmt.Errorf("salary: read salary payment: %w", err)
	}
	return payment, nil
}
