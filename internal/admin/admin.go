// Package admin implements the Admin surface: account inspection, platform
// salary transactions, Salary Pay-in intents, and the audit trail (issue 16,
// spec §14). Admin actions are deliberately read-mostly: the only money the
// Admin moves is a test Salary Pay-in into a User's Salary Account.
package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/auth"
	"github.com/FREE-TECH01/Paysplit-app/internal/id"
)

// Provider is the payment provider that carries Salary Pay-ins in v1.
const Provider = "paystack"

// Currency is the money a Salary Pay-in is denominated in.
const Currency = "NGN"

// DemoBankBaseURL is the prefilled demo-bank link returned when no adapter can
// start the credit automatically. The Admin opens it to simulate the transfer.
const DemoBankBaseURL = "https://demo-bank.paystack.test/pay"

// Salary Pay-in statuses (spec §2).
const (
	StatusPending   = "pending"
	StatusConfirmed = "confirmed"
	StatusFailed    = "failed"
)

// Sentinel errors.
var (
	ErrNotFound        = errors.New("admin: not found")
	ErrValidation      = errors.New("admin: validation error")
	ErrNoActiveAccount = errors.New("admin: user has no active salary account")
	ErrNotPending      = errors.New("admin: pay-in is not pending")
)

// IsValidation reports whether err is a validation failure.
func IsValidation(err error) bool { return errors.Is(err, ErrValidation) }

// Store persists admin reads, Salary Pay-ins, and audit rows.
type Store struct {
	pool *pgxpool.Pool
}

// NewStore builds a Store over the given pool.
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// UserSummary is one row in the admin User list. It carries no secrets and no
// raw identity data.
type UserSummary struct {
	ID                  string
	FirstName           string
	LastName            string
	Email               string
	EmailVerifiedAt     *time.Time
	KYCStatus           string
	SalaryAccountStatus string
	CreatedAt           time.Time
}

// SalaryAccount is the Admin's view of a User's Salary Account.
type SalaryAccount struct {
	AccountNumber     string
	AccountName       string
	BankName          string
	Status            string
	ExpectedSalaryDay *int
}

// UserDetail is one User with the support fields an Admin needs.
type UserDetail struct {
	UserSummary
	SalaryAccount *SalaryAccount
}

// SalaryTransaction is one platform Salary Payment with the User it belongs to
// and the automatic Split Execution, when one ran.
type SalaryTransaction struct {
	ID                   string
	UserID               string
	UserEmail            string
	UserFirstName        string
	UserLastName         string
	Provider             string
	ProviderReference    string
	PayCycle             string
	AmountMinor          int64
	AllocatedMinor       int64
	RemainingMinor       int64
	Currency             string
	SplitExecutionStatus string
	OccurredAt           time.Time
	CreatedAt            time.Time
}

// PayIn is one Salary Pay-in intent.
type PayIn struct {
	ID                  string
	AdminID             string
	UserID              string
	UserEmail           string
	UserFirstName       string
	UserLastName        string
	SalaryAccountNumber string
	AmountMinor         int64
	Currency            string
	Status              string
	Provider            string
	ProviderReference   string
	DemoBankURL         string
	TestMode            bool
	SalaryPaymentID     string
	CreatedAt           time.Time
	UpdatedAt           time.Time
	ConfirmedAt         *time.Time
}

// AuditEntry is one audit row. Diff must be redacted: it never contains a
// request body, a password, or raw identity data (spec §17).
type AuditEntry struct {
	ActorID   string
	ActorRole string
	Action    string
	Resource  string
	Diff      map[string]any
	IP        string
	UserAgent string
	RequestID string
}

// ListUsers returns customer accounts matching search, newest first. Admins are
// not part of the customer list.
func (s *Store) ListUsers(ctx context.Context, search string, limit int) ([]UserSummary, error) {
	limit = normalizeLimit(limit)
	rows, err := s.pool.Query(ctx,
		`SELECT u.id, u.first_name, u.last_name, u.email, u.email_verified_at, u.created_at,
		        coalesce(k.status, 'not_started'),
		        coalesce(sa.status, '')
		 FROM users u
		 LEFT JOIN kyc_states k ON k.user_id = u.id
		 LEFT JOIN salary_accounts sa ON sa.user_id = u.id
		 WHERE u.role = $1
		   AND ($2 = '' OR u.email ILIKE '%' || $2 || '%'
		        OR u.first_name ILIKE '%' || $2 || '%'
		        OR u.last_name ILIKE '%' || $2 || '%')
		 ORDER BY u.created_at DESC, u.id
		 LIMIT $3`,
		auth.RoleUser, strings.TrimSpace(search), limit)
	if err != nil {
		return nil, fmt.Errorf("admin: list users: %w", err)
	}
	defer rows.Close()

	users := make([]UserSummary, 0, limit)
	for rows.Next() {
		var user UserSummary
		if err := rows.Scan(&user.ID, &user.FirstName, &user.LastName, &user.Email,
			&user.EmailVerifiedAt, &user.CreatedAt, &user.KYCStatus, &user.SalaryAccountStatus); err != nil {
			return nil, fmt.Errorf("admin: read user: %w", err)
		}
		users = append(users, user)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("admin: list users: %w", err)
	}
	return users, nil
}

// GetUserDetail returns one customer account with its Salary Account.
func (s *Store) GetUserDetail(ctx context.Context, userID string) (*UserDetail, error) {
	detail := &UserDetail{}
	var accountNumber, accountName, bankName, accountStatus *string
	var expectedDay *int
	err := s.pool.QueryRow(ctx,
		`SELECT u.id, u.first_name, u.last_name, u.email, u.email_verified_at, u.created_at,
		        coalesce(k.status, 'not_started'),
		        sa.account_number, sa.account_name, sa.bank_name, sa.status, sa.expected_salary_day
		 FROM users u
		 LEFT JOIN kyc_states k ON k.user_id = u.id
		 LEFT JOIN salary_accounts sa ON sa.user_id = u.id
		 WHERE u.id = $1 AND u.role = $2`,
		userID, auth.RoleUser).Scan(
		&detail.ID, &detail.FirstName, &detail.LastName, &detail.Email,
		&detail.EmailVerifiedAt, &detail.CreatedAt, &detail.KYCStatus,
		&accountNumber, &accountName, &bankName, &accountStatus, &expectedDay)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("%w: user not found", ErrNotFound)
		}
		return nil, fmt.Errorf("admin: read user: %w", err)
	}
	if accountNumber != nil {
		detail.SalaryAccount = &SalaryAccount{
			AccountNumber:     *accountNumber,
			AccountName:       deref(accountName),
			BankName:          deref(bankName),
			Status:            deref(accountStatus),
			ExpectedSalaryDay: expectedDay,
		}
		detail.SalaryAccountStatus = deref(accountStatus)
	}
	return detail, nil
}

// ListSalaryTransactions returns platform Salary Payments matching search,
// newest first.
func (s *Store) ListSalaryTransactions(ctx context.Context, search string, limit int) ([]SalaryTransaction, error) {
	limit = normalizeLimit(limit)
	rows, err := s.pool.Query(ctx,
		`SELECT sp.id, sp.user_id, u.email, u.first_name, u.last_name,
		        sp.provider, sp.provider_reference, sp.pay_cycle,
		        sp.amount_minor, sp.allocated_minor, sp.remaining_minor, sp.currency,
		        coalesce(se.status, ''), sp.occurred_at, sp.created_at
		 FROM salary_payments sp
		 JOIN users u ON u.id = sp.user_id
		 LEFT JOIN split_executions se
		   ON se.salary_payment_id = sp.id AND se.trigger_kind = 'automatic'
		 WHERE ($1 = '' OR u.email ILIKE '%' || $1 || '%'
		        OR u.first_name ILIKE '%' || $1 || '%'
		        OR u.last_name ILIKE '%' || $1 || '%'
		        OR sp.provider_reference ILIKE '%' || $1 || '%')
		 ORDER BY sp.occurred_at DESC, sp.id
		 LIMIT $2`,
		strings.TrimSpace(search), limit)
	if err != nil {
		return nil, fmt.Errorf("admin: list salary transactions: %w", err)
	}
	defer rows.Close()

	transactions := make([]SalaryTransaction, 0, limit)
	for rows.Next() {
		var tx SalaryTransaction
		if err := rows.Scan(&tx.ID, &tx.UserID, &tx.UserEmail, &tx.UserFirstName, &tx.UserLastName,
			&tx.Provider, &tx.ProviderReference, &tx.PayCycle,
			&tx.AmountMinor, &tx.AllocatedMinor, &tx.RemainingMinor, &tx.Currency,
			&tx.SplitExecutionStatus, &tx.OccurredAt, &tx.CreatedAt); err != nil {
			return nil, fmt.Errorf("admin: read salary transaction: %w", err)
		}
		transactions = append(transactions, tx)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("admin: list salary transactions: %w", err)
	}
	return transactions, nil
}

// CreatePayIn records a Salary Pay-in intent for a User's active Salary
// Account and returns it with a prefilled demo-bank link. The intent stays
// pending until a signed charge.success webhook carrying its provider
// reference confirms it.
func (s *Store) CreatePayIn(ctx context.Context, adminID, userID string, amountMinor int64) (*PayIn, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, fmt.Errorf("%w: user_id is required", ErrValidation)
	}
	if amountMinor <= 0 {
		return nil, fmt.Errorf("%w: amount_minor must be positive", ErrValidation)
	}

	var email, firstName, lastName, accountNumber string
	err := s.pool.QueryRow(ctx,
		`SELECT u.email, u.first_name, u.last_name, sa.account_number
		 FROM users u
		 JOIN salary_accounts sa ON sa.user_id = u.id
		 WHERE u.id = $1 AND u.role = $2 AND sa.status = 'active'`,
		userID, auth.RoleUser).Scan(&email, &firstName, &lastName, &accountNumber)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("%w: the User has no active Salary Account", ErrNoActiveAccount)
		}
		return nil, fmt.Errorf("admin: find salary account: %w", err)
	}

	payInID, err := id.New("pin_")
	if err != nil {
		return nil, err
	}
	providerReference, err := id.New("pinref_")
	if err != nil {
		return nil, err
	}
	demoURL := fmt.Sprintf("%s?reference=%s&account_number=%s&amount_minor=%d&currency=%s",
		DemoBankBaseURL, providerReference, accountNumber, amountMinor, Currency)

	if _, err := s.pool.Exec(ctx,
		`INSERT INTO salary_payins
		   (id, admin_id, user_id, amount_minor, currency, status, provider,
		    provider_reference, demo_bank_url)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		payInID, adminID, userID, amountMinor, Currency, StatusPending, Provider,
		providerReference, demoURL); err != nil {
		return nil, fmt.Errorf("admin: create pay-in: %w", err)
	}
	return s.GetPayIn(ctx, payInID)
}

// GetPayIn returns one Salary Pay-in.
func (s *Store) GetPayIn(ctx context.Context, payInID string) (*PayIn, error) {
	payIn := &PayIn{}
	err := s.pool.QueryRow(ctx,
		`SELECT p.id, p.admin_id, p.user_id, u.email, u.first_name, u.last_name,
		        coalesce(sa.account_number, ''), p.amount_minor, p.currency, p.status,
		        p.provider, p.provider_reference, p.demo_bank_url, p.test_mode,
		        coalesce(p.salary_payment_id, ''), p.created_at, p.updated_at, p.confirmed_at
		 FROM salary_payins p
		 JOIN users u ON u.id = p.user_id
		 LEFT JOIN salary_accounts sa ON sa.user_id = p.user_id
		 WHERE p.id = $1`, payInID).Scan(
		&payIn.ID, &payIn.AdminID, &payIn.UserID, &payIn.UserEmail,
		&payIn.UserFirstName, &payIn.UserLastName, &payIn.SalaryAccountNumber,
		&payIn.AmountMinor, &payIn.Currency, &payIn.Status, &payIn.Provider,
		&payIn.ProviderReference, &payIn.DemoBankURL, &payIn.TestMode,
		&payIn.SalaryPaymentID, &payIn.CreatedAt, &payIn.UpdatedAt, &payIn.ConfirmedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("%w: pay-in not found", ErrNotFound)
		}
		return nil, fmt.Errorf("admin: read pay-in: %w", err)
	}
	return payIn, nil
}

// ListPayIns returns Salary Pay-ins, optionally filtered by status, newest
// first.
func (s *Store) ListPayIns(ctx context.Context, status string, limit int) ([]PayIn, error) {
	limit = normalizeLimit(limit)
	rows, err := s.pool.Query(ctx,
		`SELECT p.id, p.admin_id, p.user_id, u.email, u.first_name, u.last_name,
		        coalesce(sa.account_number, ''), p.amount_minor, p.currency, p.status,
		        p.provider, p.provider_reference, p.demo_bank_url, p.test_mode,
		        coalesce(p.salary_payment_id, ''), p.created_at, p.updated_at, p.confirmed_at
		 FROM salary_payins p
		 JOIN users u ON u.id = p.user_id
		 LEFT JOIN salary_accounts sa ON sa.user_id = p.user_id
		 WHERE ($1 = '' OR p.status = $1)
		 ORDER BY p.created_at DESC, p.id
		 LIMIT $2`,
		strings.TrimSpace(status), limit)
	if err != nil {
		return nil, fmt.Errorf("admin: list pay-ins: %w", err)
	}
	defer rows.Close()

	payIns := make([]PayIn, 0, limit)
	for rows.Next() {
		var payIn PayIn
		if err := rows.Scan(&payIn.ID, &payIn.AdminID, &payIn.UserID, &payIn.UserEmail,
			&payIn.UserFirstName, &payIn.UserLastName, &payIn.SalaryAccountNumber,
			&payIn.AmountMinor, &payIn.Currency, &payIn.Status, &payIn.Provider,
			&payIn.ProviderReference, &payIn.DemoBankURL, &payIn.TestMode,
			&payIn.SalaryPaymentID, &payIn.CreatedAt, &payIn.UpdatedAt, &payIn.ConfirmedAt); err != nil {
			return nil, fmt.Errorf("admin: read pay-in: %w", err)
		}
		payIns = append(payIns, payIn)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("admin: list pay-ins: %w", err)
	}
	return payIns, nil
}

// MarkTestMode records that a pending Pay-in was credited by the test-only
// simulate-credit fallback.
func (s *Store) MarkTestMode(ctx context.Context, payInID string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE salary_payins SET test_mode = true, updated_at = now()
		 WHERE id = $1 AND status = $2`, payInID, StatusPending)
	if err != nil {
		return fmt.Errorf("admin: mark pay-in test mode: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: pay-in is not pending", ErrNotPending)
	}
	return nil
}

// ConfirmPayIn marks the pending Pay-in carrying providerReference confirmed
// and links the Salary Payment created by the webhook path. A confirmed
// Pay-in is left untouched, so a replayed webhook is a no-op.
func (s *Store) ConfirmPayIn(ctx context.Context, providerReference, salaryPaymentID string) (bool, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE salary_payins
		 SET status = $2, salary_payment_id = $3, confirmed_at = now(),
		     demo_bank_url = '', updated_at = now()
		 WHERE provider_reference = $1 AND status = $4`,
		providerReference, StatusConfirmed, salaryPaymentID, StatusPending)
	if err != nil {
		return false, fmt.Errorf("admin: confirm pay-in: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// RecordAudit writes one admin action to the audit trail.
func (s *Store) RecordAudit(ctx context.Context, entry AuditEntry) error {
	if entry.ActorRole == "" {
		entry.ActorRole = auth.RoleAdmin
	}
	if entry.Diff == nil {
		entry.Diff = map[string]any{}
	}
	diff, err := json.Marshal(entry.Diff)
	if err != nil {
		return fmt.Errorf("admin: encode audit diff: %w", err)
	}
	auditID, err := id.New("aud_")
	if err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO audit_logs
		   (id, actor_id, actor_role, action, resource, diff, ip, user_agent, request_id)
		 VALUES ($1, nullif($2, ''), $3, $4, $5, $6, $7, $8, $9)`,
		auditID, entry.ActorID, entry.ActorRole, entry.Action, entry.Resource,
		diff, entry.IP, entry.UserAgent, entry.RequestID); err != nil {
		return fmt.Errorf("admin: record audit: %w", err)
	}
	return nil
}

// EnsureSeeded creates the single admin account from configuration, or sets an
// existing account with that email to the admin role. The password hash is only
// written on insert: a later restart with ADMIN_PASSWORD set never overwrites an
// admin password changed through the API. There is no admin self-signup
// endpoint (spec §14).
func EnsureSeeded(ctx context.Context, pool *pgxpool.Pool, email, password string) (bool, error) {
	email = auth.NormalizeEmail(email)
	if email == "" || password == "" {
		return false, nil
	}
	if err := auth.ValidateEmail(email); err != nil {
		return false, fmt.Errorf("admin: admin email: %w", err)
	}
	if err := auth.ValidatePassword(password); err != nil {
		return false, fmt.Errorf("admin: admin password: %w", err)
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return false, err
	}
	userID, err := id.New("usr_")
	if err != nil {
		return false, err
	}
	tag, err := pool.Exec(ctx,
		`INSERT INTO users (id, first_name, last_name, email, password_hash, role, email_verified_at)
		 VALUES ($1, 'PaySplit', 'Admin', $2, $3, $4, now())
		 ON CONFLICT (email) DO UPDATE SET
		   role = EXCLUDED.role, updated_at = now()`,
		userID, email, hash, auth.RoleAdmin)
	if err != nil {
		return false, fmt.Errorf("admin: seed admin: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

func normalizeLimit(limit int) int {
	switch {
	case limit <= 0:
		return 20
	case limit > 100:
		return 100
	default:
		return limit
	}
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
