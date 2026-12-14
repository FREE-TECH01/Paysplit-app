// Package beneficiaries implements Beneficiaries: a User's payment
// recipients. Account numbers are resolved through the PaymentProvider port,
// stored encrypted with AES-256-GCM, and only ever surface masked (spec §7,
// §17). Deletion is soft; the Split Rule guard lives on the HTTP surface
// (destinationChecker) because Split Rules are the sole claimant.
package beneficiaries

import (
"database/sql"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/cipher"
	"github.com/FREE-TECH01/Paysplit-app/internal/id"
	"github.com/FREE-TECH01/Paysplit-app/internal/kyc"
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
)

// IsValidation reports whether an error is a beneficiaries validation failure.
func IsValidation(err error) bool { return errors.Is(err, ErrValidation) }

// bankCacheTTL bounds how stale the provider bank list may get (spec §7:
// "Cache the Paystack bank list").
const bankCacheTTL = time.Hour

// Status is the Beneficiary lifecycle: active or soft-deleted.
type Status string

const (
	StatusActive  Status = "active"
	StatusDeleted Status = "deleted"
)

// Beneficiary is one of a User's payment recipients. The raw account number
// never leaves this package and is never carried on the struct; only the
// masked display form is.
type Beneficiary struct {
	ID                  string
	UserID              string
	Name                string
	Category            string
	BankCode            string
	BankName            string
	AccountNumberMasked string
	AccountName         string
	Narration           string
	Status              Status
	// RecipientCode is the payment provider's transfer recipient for this
	// Beneficiary, cached so later transfers reuse it (issue 06).
	RecipientCode string
}

// Input is the create or update request.
type Input struct {
	Name          string
	Category      string
	BankCode      string
	AccountNumber string
	Narration     string
}

// fields is the resolved, validated form of an Input: everything Create and
// Update need after the provider round trips.
type fields struct {
	Name          string
	Category      string
	BankCode      string
	BankName      string
	AccountName   string
	AccountNumber string
	Narration     string
}

// Store persists Beneficiaries and owns account-number encryption.
type Store struct {
	pool     *pgxpool.Pool
	provider provider.PaymentProvider
	cipher   *cipher.Box

	banksMu sync.Mutex
	banks   []provider.Bank
	banksAt time.Time
}

// NewStore builds a Store. The payment provider resolves account names and
// supplies the bank list; box seals account numbers at rest.
func NewStore(pool *pgxpool.Pool, payment provider.PaymentProvider, box *cipher.Box) *Store {
	return &Store{pool: pool, provider: payment, cipher: box}
}

// Create validates the bank code, resolves the account through the provider,
// and stores the account number encrypted.
func (s *Store) Create(ctx context.Context, userID string, input Input) (*Beneficiary, error) {
	resolved, err := s.prepare(ctx, input)
	if err != nil {
		return nil, err
	}
	beneficiaryID, err := id.New("ben_")
	if err != nil {
		return nil, fmt.Errorf("beneficiaries: %w", err)
	}
	sealed, err := s.cipher.Seal([]byte(resolved.AccountNumber))
	if err != nil {
		return nil, fmt.Errorf("beneficiaries: seal account number: %w", err)
	}
	_, err = s.pool.Exec(ctx,
		`INSERT INTO beneficiaries
		 (id, user_id, name, category, bank_code, bank_name, account_number_enc,
		  account_number_masked, account_name, narration, status)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		beneficiaryID, userID, resolved.Name, resolved.Category,
		resolved.BankCode, resolved.BankName, sealed,
		kyc.MaskIdentifier(resolved.AccountNumber), resolved.AccountName, resolved.Narration,
		string(StatusActive))
	if err != nil {
		return nil, fmt.Errorf("beneficiaries: insert: %w", err)
	}
	return s.Get(ctx, userID, beneficiaryID)
}

// prepare validates the input and performs every provider round trip Create
// and Update share: one bank-list lookup, one account resolution.
func (s *Store) prepare(ctx context.Context, input Input) (*fields, error) {
	if strings.TrimSpace(input.Name) == "" || len(input.Name) > 100 {
		return nil, fmt.Errorf("%w: name must be 1-100 characters", ErrValidation)
	}
	if strings.TrimSpace(input.AccountNumber) == "" {
		return nil, fmt.Errorf("%w: account number is required", ErrValidation)
	}
	bankName, err := s.bankName(ctx, input.BankCode)
	if err != nil {
		return nil, err
	}
	resolved, err := s.provider.ResolveAccount(ctx, provider.ResolveAccountRequest{
		AccountNumber: input.AccountNumber,
		BankCode:      input.BankCode,
	})
	if err != nil {
		return nil, fmt.Errorf("beneficiaries: resolve account: %w", err)
	}
	if resolved.AccountName == "" {
		return nil, ErrUnresolvedAccount
	}
	return &fields{
		Name:          input.Name,
		Category:      input.Category,
		BankCode:      input.BankCode,
		BankName:      bankName,
		AccountName:   resolved.AccountName,
		AccountNumber: input.AccountNumber,
		Narration:     input.Narration,
	}, nil
}

// bankName returns the provider bank name for a code, validating it against
// the cached bank list (spec §7).
func (s *Store) bankName(ctx context.Context, code string) (string, error) {
	if strings.TrimSpace(code) == "" {
		return "", fmt.Errorf("%w: bank code is required", ErrValidation)
	}
	banks, err := s.banksCached(ctx)
	if err != nil {
		return "", err
	}
	for _, bank := range banks {
		if bank.Code == code {
			return bank.Name, nil
		}
	}
	return "", ErrUnknownBankCode
}

// banksCached returns the provider bank list, refetching at most once per TTL.
func (s *Store) banksCached(ctx context.Context) ([]provider.Bank, error) {
	s.banksMu.Lock()
	defer s.banksMu.Unlock()
	if s.banks != nil && time.Since(s.banksAt) < bankCacheTTL {
		return s.banks, nil
	}
	banks, err := s.provider.ListBanks(ctx)
	if err != nil {
		return nil, fmt.Errorf("beneficiaries: list banks: %w", err)
	}
	s.banks = banks
	s.banksAt = time.Now()
	return s.banks, nil
}

// Get returns one Beneficiary the User owns, or ErrNotFound.
func (s *Store) Get(ctx context.Context, userID, beneficiaryID string) (*Beneficiary, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT id, user_id, name, category, bank_code, bank_name,
		        account_number_masked, account_name, narration, recipient_code, status
		 FROM beneficiaries
		 WHERE id = $1 AND user_id = $2 AND status = 'active'`,
		beneficiaryID, userID)
	beneficiary := &Beneficiary{}
	var status string
var recipientCode sql.NullString
	err := row.Scan(&beneficiary.ID, &beneficiary.UserID, &beneficiary.Name, &beneficiary.Category,
		&beneficiary.BankCode, &beneficiary.BankName,
		&beneficiary.AccountNumberMasked, &beneficiary.AccountName, &beneficiary.Narration,
		&recipientCode, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("beneficiaries: get: %w", err)
	}
	if recipientCode.Valid {
beneficiary.RecipientCode = recipientCode.String
}
beneficiary.Status = Status(status)
	return beneficiary, nil
}

// List returns the User's active Beneficiaries, oldest first.
func (s *Store) List(ctx context.Context, userID string) ([]*Beneficiary, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, user_id, name, category, bank_code, bank_name,
		        account_number_masked, account_name, narration, recipient_code, status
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
var recipientCode sql.NullString
		if err := rows.Scan(&beneficiary.ID, &beneficiary.UserID, &beneficiary.Name, &beneficiary.Category,
			&beneficiary.BankCode, &beneficiary.BankName,
			&beneficiary.AccountNumberMasked, &beneficiary.AccountName, &beneficiary.Narration,
			&recipientCode, &status); err != nil {
			return nil, fmt.Errorf("beneficiaries: scan: %w", err)
		}
		if recipientCode.Valid {
beneficiary.RecipientCode = recipientCode.String
}
beneficiary.Status = Status(status)
		beneficiaries = append(beneficiaries, beneficiary)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("beneficiaries: rows: %w", err)
	}
	return beneficiaries, nil
}

// Update re-resolves the account and replaces the Beneficiary's fields. The
// conditional UPDATE is the ownership and liveness guard: a row deleted or
// taken between the read and the write yields ErrNotFound.
func (s *Store) Update(ctx context.Context, userID, beneficiaryID string, input Input) (*Beneficiary, error) {
	if _, err := s.Get(ctx, userID, beneficiaryID); err != nil {
		return nil, err
	}
	// An update without a new account number re-resolves the stored one: the
	// spec requires resolution on every update, and a partial PATCH should not
	// force the client to resend the number.
	if strings.TrimSpace(input.AccountNumber) == "" {
		var sealed []byte
		err := s.pool.QueryRow(ctx,
			`SELECT account_number_enc FROM beneficiaries
			 WHERE id = $1 AND user_id = $2 AND status = 'active'`,
			beneficiaryID, userID).Scan(&sealed)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, ErrNotFound
			}
			return nil, fmt.Errorf("beneficiaries: read account number: %w", err)
		}
		opened, err := s.cipher.Open(sealed)
		if err != nil {
			return nil, fmt.Errorf("beneficiaries: open account number: %w", err)
		}
		input.AccountNumber = string(opened)
	}
	resolved, err := s.prepare(ctx, input)
	if err != nil {
		return nil, err
	}
	sealed, err := s.cipher.Seal([]byte(resolved.AccountNumber))
	if err != nil {
		return nil, fmt.Errorf("beneficiaries: seal account number: %w", err)
	}

	tag, err := s.pool.Exec(ctx,
		`UPDATE beneficiaries
		 SET name = $3, category = $4, bank_code = $5, bank_name = $6,
		     account_number_enc = $7, account_number_masked = $8,
		     account_name = $9, narration = $10, updated_at = now()
		 WHERE id = $1 AND user_id = $2 AND status = 'active'`,
		beneficiaryID, userID, resolved.Name, resolved.Category, resolved.BankCode, resolved.BankName,
		sealed, kyc.MaskIdentifier(resolved.AccountNumber), resolved.AccountName, resolved.Narration)
	if err != nil {
		return nil, fmt.Errorf("beneficiaries: update: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.Get(ctx, userID, beneficiaryID)
}

// Delete soft-deletes the Beneficiary. The Split Rule guard runs on the HTTP
// surface (destinationChecker) before this is called.
func (s *Store) Delete(ctx context.Context, userID, beneficiaryID string) error {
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

// PayoutDetails are the provider-facing payout details of a Beneficiary.
// PayoutDetails is the only path that hands a raw account number back out of
// this package; it exists for the Transfer hand-off (issue 12) and for nothing
// else, so every other caller keeps working with the masked display value.
type PayoutDetails struct {
	AccountNumber string
	BankCode      string
	BankName      string
	AccountName   string
	Narration     string
	// RecipientCode is the cached payment provider transfer recipient code,
	// empty until the first transfer creates one (issue 06).
	RecipientCode string
}

// PayoutDetails returns the decrypted payout details of one Beneficiary the
// User owns, or ErrNotFound when the Beneficiary is missing or soft-deleted. A
// deleted Beneficiary cannot be paid, so a Transfer against one fails.
func (s *Store) PayoutDetails(ctx context.Context, userID, beneficiaryID string) (*PayoutDetails, error) {
	var sealed []byte
	var recipientCode sql.NullString
	details := PayoutDetails{}
	err := s.pool.QueryRow(ctx,
		`SELECT account_number_enc, bank_code, bank_name, account_name, narration,
		        recipient_code
		 FROM beneficiaries
		 WHERE id = $1 AND user_id = $2 AND status = 'active'`,
		beneficiaryID, userID).Scan(&sealed, &details.BankCode, &details.BankName,
		&details.AccountName, &details.Narration, &recipientCode)
	if err == nil && recipientCode.Valid {
		details.RecipientCode = recipientCode.String
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("beneficiaries: read payout details: %w", err)
	}
	opened, err := s.cipher.Open(sealed)
	if err != nil {
		return nil, fmt.Errorf("beneficiaries: open account number: %w", err)
	}
	details.AccountNumber = string(opened)
	return &details, nil
}

// RecordRecipientCode caches the payment provider's transfer recipient code on
// the Beneficiary row so later transfers reuse it instead of creating a new
// provider recipient (issue 06). A missing Beneficiary reports ErrNotFound.
func (s *Store) RecordRecipientCode(ctx context.Context, userID, beneficiaryID, code string) error {
	if strings.TrimSpace(code) == "" {
		return fmt.Errorf("%w: a recipient code is required", ErrValidation)
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE beneficiaries SET recipient_code = $1, updated_at = now()
		 WHERE id = $2 AND user_id = $3 AND status = 'active'`,
		code, beneficiaryID, userID)
	if err != nil {
		return fmt.Errorf("beneficiaries: record recipient code: %w", err)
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
	if _, err := s.bankName(ctx, bankCode); err != nil {
		return "", err
	}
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
