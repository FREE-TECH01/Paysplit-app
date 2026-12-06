// Package beneficiaries implements Beneficiaries: a User's payment
// recipients. Account numbers are resolved through the PaymentProvider port,
// stored encrypted with AES-256-GCM, and only ever surface masked (spec §7,
// §17). Deletion is soft and blocked while a Split Rule targets the
// Beneficiary.
package beneficiaries

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/cipher"
	"github.com/FREE-TECH01/Paysplit-app/internal/id"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
)

// Sentinel errors for beneficiary operations.
var (
	// ErrNotFound reports a Beneficiary the User does not own.
	ErrNotFound = errors.New("beneficiaries: beneficiary not found")
	// ErrValidation reports malformed beneficiary input.
	ErrValidation = errors.New("beneficiaries: invalid input")
	// ErrUnresolvedAccount reports a provider that could not confirm the
	// account name (spec §7: resolution success is required).
	ErrUnresolvedAccount = errors.New("beneficiaries: account could not be resolved")
	// ErrUnknownBankCode reports a bank code absent from the provider bank list.
	ErrUnknownBankCode = errors.New("beneficiaries: unknown bank code")
	// ErrInUse reports a deletion blocked by a Split Rule targeting the
	// Beneficiary (spec §7).
	ErrInUse = errors.New("beneficiaries: a split rule still targets this beneficiary")
)

// IsValidation reports whether an error is a beneficiaries validation failure.
func IsValidation(err error) bool { return errors.Is(err, ErrValidation) }

// Status is the Beneficiary lifecycle: active or soft-deleted.
type Status string

const (
	StatusActive  Status = "active"
	StatusDeleted Status = "deleted"
)

// Beneficiary is one of a User's payment recipients. AccountNumber never
// leaves this package; AccountNumberMasked is the display form.
type Beneficiary struct {
	ID                  string
	UserID              string
	Name                string
	Category            string
	BankCode            string
	BankName            string
	AccountNumberMasked string
	AccountNumberEnc    []byte
	AccountName         string
	Narration           string
	Status              Status
}

// Input is the create or update request.
type Input struct {
	Name          string
	Category      string
	BankCode      string
	AccountNumber string
	Narration     string
}

// Store persists Beneficiaries and owns account-number encryption.
type Store struct {
	pool     *pgxpool.Pool
	provider provider.PaymentProvider
	cipher   *cipher.Box
	inUse    func(ctx context.Context, beneficiaryID string) (bool, error)
}

// NewStore builds a Store. The payment provider resolves account names and
// supplies the bank list; box seals account numbers at rest.
func NewStore(pool *pgxpool.Pool, payment provider.PaymentProvider, box *cipher.Box) *Store {
	return &Store{pool: pool, provider: payment, cipher: box}
}

// SetInUseChecker installs the guard that refuses deletion while a Split Rule
// targets the Beneficiary. The checker arrives with Split Rules (issue 10);
// until then nothing reports the Beneficiary in use.
func (s *Store) SetInUseChecker(checker func(ctx context.Context, beneficiaryID string) (bool, error)) {
	s.inUse = checker
}

// Create validates the bank code, resolves the account through the provider,
// and stores the account number encrypted.
func (s *Store) Create(ctx context.Context, userID string, input Input) (*Beneficiary, error) {
	if strings.TrimSpace(input.Name) == "" || len(input.Name) > 100 {
		return nil, fmt.Errorf("%w: name must be 1-100 characters", ErrValidation)
	}
	if strings.TrimSpace(input.AccountNumber) == "" {
		return nil, fmt.Errorf("%w: account number is required", ErrValidation)
	}
	if err := validateBankCode(ctx, s.provider, input.BankCode); err != nil {
		return nil, err
	}
	accountName, err := s.resolve(ctx, input.AccountNumber, input.BankCode)
	if err != nil {
		return nil, err
	}
	beneficiaryID, err := id.New("ben_")
	if err != nil {
		return nil, fmt.Errorf("beneficiaries: %w", err)
	}
	sealed, err := s.cipher.Seal([]byte(input.AccountNumber))
	if err != nil {
		return nil, fmt.Errorf("beneficiaries: seal account number: %w", err)
	}
	bankName, err := bankNameFor(ctx, s.provider, input.BankCode)
	if err != nil {
		return nil, err
	}

	beneficiary := &Beneficiary{
		ID:                  beneficiaryID,
		UserID:              userID,
		Name:                input.Name,
		Category:            input.Category,
		BankCode:            input.BankCode,
		BankName:            bankName,
		AccountNumberMasked: maskAccountNumber(input.AccountNumber),
		AccountNumberEnc:    sealed,
		AccountName:         accountName,
		Narration:           input.Narration,
		Status:              StatusActive,
	}
	_, err = s.pool.Exec(ctx,
		`INSERT INTO beneficiaries
		 (id, user_id, name, category, bank_code, bank_name, account_number_enc,
		  account_number_masked, account_name, narration, status)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		beneficiary.ID, beneficiary.UserID, beneficiary.Name, beneficiary.Category,
		beneficiary.BankCode, beneficiary.BankName, beneficiary.AccountNumberEnc,
		beneficiary.AccountNumberMasked, beneficiary.AccountName, beneficiary.Narration,
		string(beneficiary.Status))
	if err != nil {
		return nil, fmt.Errorf("beneficiaries: insert: %w", err)
	}
	return beneficiary, nil
}

// Get returns one Beneficiary the User owns, or ErrNotFound.
func (s *Store) Get(ctx context.Context, userID, beneficiaryID string) (*Beneficiary, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT id, user_id, name, category, bank_code, bank_name, account_number_enc,
		        account_number_masked, account_name, narration, status
		 FROM beneficiaries
		 WHERE id = $1 AND user_id = $2 AND status = 'active'`,
		beneficiaryID, userID)
	beneficiary := &Beneficiary{}
	var status string
	err := row.Scan(&beneficiary.ID, &beneficiary.UserID, &beneficiary.Name, &beneficiary.Category,
		&beneficiary.BankCode, &beneficiary.BankName, &beneficiary.AccountNumberEnc,
		&beneficiary.AccountNumberMasked, &beneficiary.AccountName, &beneficiary.Narration, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("beneficiaries: get: %w", err)
	}
	beneficiary.Status = Status(status)
	return beneficiary, nil
}

// resolve asks the provider to confirm the account name and normalizes
// failure to ErrUnresolvedAccount.
func (s *Store) resolve(ctx context.Context, accountNumber, bankCode string) (string, error) {
	resolved, err := s.provider.ResolveAccount(ctx, provider.ResolveAccountRequest{
		AccountNumber: accountNumber,
		BankCode:      bankCode,
	})
	if err != nil {
		return "", fmt.Errorf("beneficiaries: resolve account: %w", err)
	}
	if resolved.AccountName == "" {
		return "", ErrUnresolvedAccount
	}
	return resolved.AccountName, nil
}

// validateBankCode checks the code against the provider's bank list.
func validateBankCode(ctx context.Context, payment provider.PaymentProvider, code string) error {
	if code == "" {
		return fmt.Errorf("%w: bank code is required", ErrValidation)
	}
	bankName, err := bankNameFor(ctx, payment, code)
	if err != nil {
		return err
	}
	_ = bankName
	return nil
}

// bankNameFor returns the provider bank name for a code, or ErrUnknownBankCode.
func bankNameFor(ctx context.Context, payment provider.PaymentProvider, code string) (string, error) {
	banks, err := payment.ListBanks(ctx)
	if err != nil {
		return "", fmt.Errorf("beneficiaries: list banks: %w", err)
	}
	for _, bank := range banks {
		if bank.Code == code {
			return bank.Name, nil
		}
	}
	return "", ErrUnknownBankCode
}

// maskAccountNumber keeps only the last four digits, matching the KYC
// identifier convention.
func maskAccountNumber(accountNumber string) string {
	if len(accountNumber) <= 4 {
		return "****"
	}
	return "****" + accountNumber[len(accountNumber)-4:]
}

// List returns the User's active Beneficiaries, oldest first.
func (s *Store) List(ctx context.Context, userID string) ([]*Beneficiary, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, user_id, name, category, bank_code, bank_name, account_number_enc,
		        account_number_masked, account_name, narration, status
		 FROM beneficiaries
		 WHERE user_id = $1 AND status = 'active'
		 ORDER BY created_at, id`,
		userID)
	if err != nil {
		return nil, fmt.Errorf("beneficiaries: list: %w", err)
	}
	defer rows.Close()

	beneficiaries := []*Beneficiary{}
	for rows.Next() {
		beneficiary := &Beneficiary{}
		var status string
		if err := rows.Scan(&beneficiary.ID, &beneficiary.UserID, &beneficiary.Name, &beneficiary.Category,
			&beneficiary.BankCode, &beneficiary.BankName, &beneficiary.AccountNumberEnc,
			&beneficiary.AccountNumberMasked, &beneficiary.AccountName, &beneficiary.Narration, &status); err != nil {
			return nil, fmt.Errorf("beneficiaries: scan: %w", err)
		}
		beneficiary.Status = Status(status)
		beneficiaries = append(beneficiaries, beneficiary)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("beneficiaries: rows: %w", err)
	}
	return beneficiaries, nil
}

// Update re-resolves the account and replaces the Beneficiary's fields.
func (s *Store) Update(ctx context.Context, userID, beneficiaryID string, input Input) (*Beneficiary, error) {
	if _, err := s.Get(ctx, userID, beneficiaryID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.Name) == "" || len(input.Name) > 100 {
		return nil, fmt.Errorf("%w: name must be 1-100 characters", ErrValidation)
	}
	if strings.TrimSpace(input.AccountNumber) == "" {
		return nil, fmt.Errorf("%w: account number is required", ErrValidation)
	}
	if err := validateBankCode(ctx, s.provider, input.BankCode); err != nil {
		return nil, err
	}
	accountName, err := s.resolve(ctx, input.AccountNumber, input.BankCode)
	if err != nil {
		return nil, err
	}
	sealed, err := s.cipher.Seal([]byte(input.AccountNumber))
	if err != nil {
		return nil, fmt.Errorf("beneficiaries: seal account number: %w", err)
	}
	bankName, err := bankNameFor(ctx, s.provider, input.BankCode)
	if err != nil {
		return nil, err
	}

	tag, err := s.pool.Exec(ctx,
		`UPDATE beneficiaries
		 SET name = $3, category = $4, bank_code = $5, bank_name = $6,
		     account_number_enc = $7, account_number_masked = $8,
		     account_name = $9, narration = $10, updated_at = now()
		 WHERE id = $1 AND user_id = $2 AND status = 'active'`,
		beneficiaryID, userID, input.Name, input.Category, input.BankCode, bankName,
		sealed, maskAccountNumber(input.AccountNumber), accountName, input.Narration)
	if err != nil {
		return nil, fmt.Errorf("beneficiaries: update: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.Get(ctx, userID, beneficiaryID)
}

// Delete soft-deletes the Beneficiary, refusing while a Split Rule targets it.
func (s *Store) Delete(ctx context.Context, userID, beneficiaryID string) error {
	if s.inUse != nil {
		inUse, err := s.inUse(ctx, beneficiaryID)
		if err != nil {
			return fmt.Errorf("beneficiaries: in-use check: %w", err)
		}
		if inUse {
			return ErrInUse
		}
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE beneficiaries SET status = 'deleted', updated_at = now()
		 WHERE id = $1 AND user_id = $2 AND status = 'active'`,
		beneficiaryID, userID)
	if err != nil {
		return fmt.Errorf("beneficiaries: delete: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Lookup resolves an account through the provider without storing anything.
func (s *Store) Lookup(ctx context.Context, accountNumber, bankCode string) (string, error) {
	if strings.TrimSpace(accountNumber) == "" {
		return "", fmt.Errorf("%w: account number is required", ErrValidation)
	}
	if err := validateBankCode(ctx, s.provider, bankCode); err != nil {
		return "", err
	}
	return s.resolve(ctx, accountNumber, bankCode)
}
