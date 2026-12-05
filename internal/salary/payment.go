package salary

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/id"
	"github.com/FREE-TECH01/Paysplit-app/internal/ledger"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
)

// ProviderPayment is the provider that issues Salary Payments in v1.
const ProviderPayment = "paystack"

// Currency is the money a Salary Account is credited in.
const Currency = "NGN"

// Sentinel errors.
var (
	// ErrDuplicateCredit reports a credit already recorded for this provider
	// reference or event. The Salary Payment is the idempotency unit (ADR 0003).
	ErrDuplicateCredit = errors.New("salary: credit already recorded")
	// ErrUnknownDestination reports a credit that cannot be attributed to a User.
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

// CreditForEvent attributes a provider credit to the user whose Salary Account
// received it and records it. It deduplicates on both the provider event ID and
// the provider reference, so a redelivery never credits twice.
func (s *Store) CreditForEvent(ctx context.Context, event provider.PaymentEvent) (*SalaryPayment, error) {
	account, err := s.byAccountNumber(ctx, event.Destination)
	if err != nil {
		return nil, err
	}
	return s.RecordSalaryCredit(ctx, account, event)
}

// RecordSalaryCredit credits a salary into the user's Salary Account: it writes
// one Salary Payment keyed by provider and provider reference, claims the
// provider event, and posts the salary-receipt Journal Entry, all in one
// transaction. A redelivery is refused without crediting twice.
func (s *Store) RecordSalaryCredit(ctx context.Context, account *Account, event provider.PaymentEvent) (*SalaryPayment, error) {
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
		return nil, fmt.Errorf("%w: the credit amount must be positive", ErrValidation)
	}

	occurredAt := event.OccurredAt
	if occurredAt.IsZero() {
		occurredAt = time.Now().UTC()
	}
	currency := event.Currency
	if currency == "" {
		currency = Currency
	}
	return s.recordCredit(ctx, account.UserID, event, occurredAt, currency)
}

// recordCredit writes the Salary Payment, claims the provider event, and posts
// the ledger entry in one transaction.
func (s *Store) recordCredit(ctx context.Context, userID string, event provider.PaymentEvent, occurredAt time.Time, currency string) (*SalaryPayment, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("salary: begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var existing string
	err = tx.QueryRow(ctx,
		`SELECT id FROM salary_payments WHERE provider = $1 AND provider_reference = $2`,
		ProviderPayment, event.Reference).Scan(&existing)
	if err == nil {
		return nil, fmt.Errorf("%w", ErrDuplicateCredit)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("salary: read existing credit: %w", err)
	}

	paymentID, err := id.New("sp_")
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO salary_payments
		 (id, user_id, provider, provider_reference, pay_cycle, amount_minor, allocated_minor, remaining_minor, currency, occurred_at)
		 VALUES ($1, $2, $3, $4, $5, $6, 0, $6, $7, $8)`,
		paymentID, userID, ProviderPayment, event.Reference,
		occurredAt.UTC().Format("2006-01"), event.AmountMinor, currency, occurredAt); err != nil {
		return nil, fmt.Errorf("salary: record salary payment: %w", err)
	}

	// Claiming the provider event is what makes a redelivery a no-op even when it
	// arrives under a different provider reference.
	tag, err := tx.Exec(ctx,
		`INSERT INTO salary_payment_events (event_id, salary_payment_id) VALUES ($1, $2)
		 ON CONFLICT (event_id) DO NOTHING`, event.EventID, paymentID)
	if err != nil {
		return nil, fmt.Errorf("salary: claim provider event: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, fmt.Errorf("%w", ErrDuplicateCredit)
	}

	// The salary receipt debits PROVIDER_SETTLEMENT and credits the user's Salary
	// Account (spec §9). The ledger reference is derived from the provider
	// reference so a replay cannot post twice.
	entry := ledger.Entry{
		Reference:   "salary-receipt:" + ProviderPayment + ":" + event.Reference,
		Description: "salary credit",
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
	var userID string
	err := s.pool.QueryRow(ctx,
		`SELECT user_id FROM salary_accounts WHERE account_number = $1 AND status = $2`,
		accountNumber, string(provider.SalaryAccountActive)).Scan(&userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("%w", ErrUnknownDestination)
		}
		return nil, fmt.Errorf("salary: find salary account: %w", err)
	}
	return s.Get(ctx, userID)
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
