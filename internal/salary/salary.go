// Package salary implements Salary Account provisioning: one dedicated account
// per User, provisioned through the PaymentProvider port and reused thereafter.
package salary

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/dblock"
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

// executor is the query surface shared by the pool and a dedicated connection.
type executor interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// NewStore builds a Store over the given pool.
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// Provision returns the user's Salary Account, provisioning it through the
// payment provider when the user does not have one yet. An account that already
// exists is reused whatever its status: a failed account is only re-provisioned
// through Retry, so a read never issues a second account.
func (s *Store) Provision(ctx context.Context, payment provider.PaymentProvider, userID, email string) (*Account, error) {
	return s.provision(ctx, payment, userID, email, false)
}

// Retry provisions a Salary Account that failed, and refuses an account that is
// already active.
func (s *Store) Retry(ctx context.Context, payment provider.PaymentProvider, userID, email string) (*Account, error) {
	return s.provision(ctx, payment, userID, email, true)
}

// provision issues or reuses the user's Salary Account while holding a per-user
// advisory lock, so two concurrent requests cannot each provision a provider
// account and leave one of them orphaned. The provider call runs outside any
// transaction so a slow provider never holds a pool connection for longer than
// the lock requires.
func (s *Store) provision(ctx context.Context, payment provider.PaymentProvider, userID, email string, refuseActive bool) (*Account, error) {
	if payment == nil {
		return nil, fmt.Errorf("salary: a PaymentProvider is required")
	}

	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("salary: acquire connection: %w", err)
	}
	defer conn.Release()

	key, err := dblock.Key("salary-account", userID)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, key); err != nil {
		return nil, fmt.Errorf("salary: lock salary account: %w", err)
	}
	defer func() {
		if _, unlockErr := conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, key); unlockErr != nil {
			return
		}
	}()

	existing, err := get(ctx, conn, userID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if existing != nil {
		if !refuseActive {
			return existing, nil
		}
		switch existing.Status {
		case string(provider.SalaryAccountActive), string(provider.SalaryAccountDisabled):
			return nil, fmt.Errorf("%w", ErrActive)
		case string(provider.SalaryAccountFailed):
			// Retry re-provisions only what failed; fall through.
		default:
			return existing, nil
		}
	}

	if err := markPending(ctx, conn, userID); err != nil {
		return nil, err
	}

	issued, err := payment.ProvisionSalaryAccount(ctx, provider.ProvisionRequest{
		UserID:        userID,
		Email:         email,
		Country:       Country,
		PreferredBank: PreferredBank,
	})
	if err != nil {
		// The reason stored for the user is a fixed string; transport error text
		// is internal and never persisted or returned to the client.
		if markErr := markFailed(ctx, conn, userID, failureReason(err)); markErr != nil {
			return nil, markErr
		}
		return nil, fmt.Errorf("salary: provision salary account: %w", err)
	}
	if !isProviderStatus(issued.Status) {
		if markErr := markFailed(ctx, conn, userID, "provisioning failed"); markErr != nil {
			return nil, markErr
		}
		return nil, fmt.Errorf("salary: provider returned an unknown status %q", issued.Status)
	}

	if _, err := conn.Exec(ctx,
		`UPDATE salary_accounts SET
		   provider_reference = $2, account_number = $3, account_name = $4, bank_name = $5,
		   status = $6, failure_reason = '', updated_at = now()
		 WHERE user_id = $1`,
		userID, issued.ProviderReference, issued.AccountNumber, issued.AccountName, issued.BankName,
		string(issued.Status)); err != nil {
		if markErr := markFailed(context.WithoutCancel(ctx), conn, userID, "provisioning failed"); markErr != nil {
			return nil, markErr
		}
		return nil, fmt.Errorf("salary: record salary account: %w", err)
	}
	return get(ctx, conn, userID)
}

// failureReason maps a provider error to the fixed reason a user may see.
func failureReason(err error) string {
	if errors.Is(err, provider.ErrProviderUnavailable) {
		return "provider unavailable"
	}
	return "provisioning failed"
}

// isProviderStatus reports whether status is one the schema can store. An
// adapter mapping bug must not reach the CHECK constraint as a 500 that leaves
// the row stuck pending.
func isProviderStatus(status provider.SalaryAccountStatus) bool {
	switch status {
	case provider.SalaryAccountPending, provider.SalaryAccountActive,
		provider.SalaryAccountFailed, provider.SalaryAccountDisabled:
		return true
	}
	return false
}

// markPending records that provisioning has started, so a user always has a row
// whose status describes what is in flight.
func markPending(ctx context.Context, q executor, userID string) error {
	_, err := q.Exec(ctx,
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
func markFailed(ctx context.Context, q executor, userID, reason string) error {
	if reason == "" {
		reason = "provisioning failed"
	}
	_, err := q.Exec(ctx,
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

// RetryFailedProvisioning re-provisions the Salary Accounts whose last attempt
// failed, and the ones stuck pending past a short grace period (a process that
// died mid-provision). The hourly lifecycle job calls it. One account that
// fails again does not stop the rest; its own status records the failure.
func (s *Store) RetryFailedProvisioning(ctx context.Context, payment provider.PaymentProvider, limit int) (int, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx,
		`SELECT sa.user_id, u.email
		 FROM salary_accounts sa
		 JOIN users u ON u.id = sa.user_id
		 WHERE sa.status = $1
		    OR (sa.status = $2 AND sa.updated_at <= now() - interval '10 minutes')
		 ORDER BY sa.updated_at, sa.user_id
		 LIMIT $3`,
		string(provider.SalaryAccountFailed), string(provider.SalaryAccountPending), limit)
	if err != nil {
		return 0, fmt.Errorf("salary: list failed provisioning: %w", err)
	}
	type target struct {
		userID string
		email  string
	}
	targets := []target{}
	for rows.Next() {
		var t target
		if err := rows.Scan(&t.userID, &t.email); err != nil {
			rows.Close()
			return 0, fmt.Errorf("salary: scan failed provisioning: %w", err)
		}
		targets = append(targets, t)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, fmt.Errorf("salary: failed provisioning: %w", err)
	}
	rows.Close()

	retried := 0
	for _, t := range targets {
		if _, err := s.Retry(ctx, payment, t.userID, t.email); err != nil {
			// The account's own status records the failure; the next hourly
			// sweep tries again.
			continue
		}
		retried++
	}
	return retried, nil
}

// Get returns the user's Salary Account.
func (s *Store) Get(ctx context.Context, userID string) (*Account, error) {
	return get(ctx, s.pool, userID)
}

// get reads a Salary Account through any query surface.
func get(ctx context.Context, q executor, userID string) (*Account, error) {
	account := &Account{UserID: userID}
	err := q.QueryRow(ctx,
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
