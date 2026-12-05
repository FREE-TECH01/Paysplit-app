// Package salary implements Salary Account provisioning: one dedicated account
// per User, provisioned through the PaymentProvider port and reused thereafter.
package salary

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
)

// PreferredBank is the Paystack test-mode bank the Salary Account is issued
// against.
const PreferredBank = "test-bank"

// Country is the market the Salary Account is provisioned in.
const Country = "NG"

// Sentinel errors.
var (
	ErrValidation = errors.New("salary: validation error")
	ErrNotFound   = errors.New("salary: salary account not found")
	ErrActive     = errors.New("salary: salary account is already active")
)

// IsValidation reports whether err is a validation failure.
func IsValidation(err error) bool { return errors.Is(err, ErrValidation) }

// Account is a User's Salary Account as the API reports it.
type Account struct {
	UserID            string
	ProviderReference string
	AccountNumber     string
	AccountName       string
	BankName          string
	Status            string
	FailureReason     string
	ExpectedSalaryDay *int
}

// Store persists Salary Accounts.
type Store struct {
	pool *pgxpool.Pool
}

// NewStore builds a Store over the given pool.
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// Provision returns the user's Salary Account, provisioning it through the
// payment provider when the user does not have one yet. An account that already
// exists is reused; a failed account is provisioned again.
func (s *Store) Provision(ctx context.Context, payment provider.PaymentProvider, userID, email string) (*Account, error) {
	if payment == nil {
		return nil, fmt.Errorf("salary: a PaymentProvider is required")
	}

	existing, err := s.Get(ctx, userID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if existing != nil && existing.Status != string(provider.SalaryAccountFailed) {
		return existing, nil
	}
	return s.provision(ctx, payment, userID, email)
}

// Retry provisions a Salary Account that failed, and refuses an account that is
// already active.
func (s *Store) Retry(ctx context.Context, payment provider.PaymentProvider, userID, email string) (*Account, error) {
	existing, err := s.Get(ctx, userID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if existing != nil && existing.Status == string(provider.SalaryAccountActive) {
		return nil, fmt.Errorf("%w", ErrActive)
	}
	return s.provision(ctx, payment, userID, email)
}

// provision records a pending attempt, calls the provider, and moves the account
// to active on success or failed on provider failure. The provider call runs
// outside any transaction so a slow provider never holds a pool connection.
func (s *Store) provision(ctx context.Context, payment provider.PaymentProvider, userID, email string) (*Account, error) {
	if err := s.markPending(ctx, userID); err != nil {
		return nil, err
	}

	issued, err := payment.ProvisionSalaryAccount(ctx, provider.ProvisionRequest{
		UserID:        userID,
		Email:         email,
		Country:       Country,
		PreferredBank: PreferredBank,
	})
	if err != nil {
		reason := err.Error()
		if errors.Is(err, provider.ErrProviderUnavailable) {
			reason = "provider unavailable"
		}
		if markErr := s.markFailed(ctx, userID, reason); markErr != nil {
			return nil, markErr
		}
		return nil, fmt.Errorf("salary: provision salary account: %w", err)
	}

	if _, err := s.pool.Exec(ctx,
		`UPDATE salary_accounts SET
		   provider_reference = $2, account_number = $3, account_name = $4, bank_name = $5,
		   status = $6, failure_reason = '', updated_at = now()
		 WHERE user_id = $1`,
		userID, issued.ProviderReference, issued.AccountNumber, issued.AccountName, issued.BankName,
		string(issued.Status)); err != nil {
		return nil, fmt.Errorf("salary: record salary account: %w", err)
	}
	return s.Get(ctx, userID)
}

// markPending records that provisioning has started, so a user always has a row
// whose status describes what is in flight.
func (s *Store) markPending(ctx context.Context, userID string) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO salary_accounts (user_id, status, failure_reason)
		 VALUES ($1, $2, '')
		 ON CONFLICT (user_id) DO UPDATE SET
		   status = EXCLUDED.status, failure_reason = '', updated_at = now()`,
		userID, string(provider.SalaryAccountPending))
	if err != nil {
		return fmt.Errorf("salary: record pending account: %w", err)
	}
	return nil
}

// markFailed records a failed provisioning attempt with the reason the user will
// see on retry.
func (s *Store) markFailed(ctx context.Context, userID, reason string) error {
	if reason == "" {
		reason = "provisioning failed"
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO salary_accounts (user_id, status, failure_reason)
		 VALUES ($1, $2, $3)
		 ON CONFLICT (user_id) DO UPDATE SET
		   status = EXCLUDED.status, failure_reason = EXCLUDED.failure_reason, updated_at = now()`,
		userID, string(provider.SalaryAccountFailed), reason)
	if err != nil {
		return fmt.Errorf("salary: record failed account: %w", err)
	}
	return nil
}

// Get returns the user's Salary Account.
func (s *Store) Get(ctx context.Context, userID string) (*Account, error) {
	account := &Account{UserID: userID}
	err := s.pool.QueryRow(ctx,
		`SELECT coalesce(provider_reference, ''), account_number, account_name, bank_name, status, failure_reason, expected_salary_day
		 FROM salary_accounts WHERE user_id = $1`, userID).
		Scan(&account.ProviderReference, &account.AccountNumber, &account.AccountName,
			&account.BankName, &account.Status, &account.FailureReason, &account.ExpectedSalaryDay)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("%w", ErrNotFound)
		}
		return nil, fmt.Errorf("salary: read salary account: %w", err)
	}
	return account, nil
}

// SetExpectedSalaryDay validates and stores the day of the month the user
// expects to be paid.
func (s *Store) SetExpectedSalaryDay(ctx context.Context, userID string, day int) (*Account, error) {
	if day < 1 || day > 31 {
		return nil, fmt.Errorf("%w: expected salary day must be between 1 and 31; got %d", ErrValidation, day)
	}

	tag, err := s.pool.Exec(ctx,
		`UPDATE salary_accounts SET expected_salary_day = $2, updated_at = now() WHERE user_id = $1`,
		userID, day)
	if err != nil {
		return nil, fmt.Errorf("salary: set expected salary day: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, fmt.Errorf("%w", ErrNotFound)
	}

	account, err := s.Get(ctx, userID)
	if err != nil {
		return nil, err
	}
	account.ExpectedSalaryDay = &day
	return account, nil
}

// Balance reports the user's Salary Account balance. Provisioning creates the
// account with a zero balance in NGN; ledger-derived balances land with the
// ledger slice.
func (s *Store) Balance(ctx context.Context, userID string) (Balance, error) {
	if _, err := s.Get(ctx, userID); err != nil {
		return Balance{}, err
	}
	return Balance{AmountMinor: 0, Currency: "NGN"}, nil
}

// Balance is a Salary Account balance in minor units.
type Balance struct {
	AmountMinor int64
	Currency    string
}
