// Package wallets implements Wallets: a User's earmarks for allocated funds,
// soft-delete only, with balances derived from Ledger Postings (ADR 0006).
// A Wallet Return moves all or part of a Wallet balance back to the Salary
// Account as an internal Ledger move (spec §7).
package wallets

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/dblock"
	"github.com/FREE-TECH01/Paysplit-app/internal/id"
	"github.com/FREE-TECH01/Paysplit-app/internal/ledger"
)

// Sentinel errors for wallet operations.
var (
	// ErrNotFound reports a Wallet the User does not own.
	ErrNotFound = errors.New("wallets: wallet not found")
	// ErrDuplicateName reports an active Wallet whose name the User already uses.
	ErrDuplicateName = errors.New("wallets: an active wallet already uses this name")
	// ErrValidation reports a malformed wallet input.
	ErrValidation = errors.New("wallets: invalid input")
	// ErrBalanceNonZero reports a deletion refused while funds remain (spec §7).
	ErrBalanceNonZero = errors.New("wallets: wallet balance is greater than zero")
)

// IsValidation reports whether an error is a wallets validation failure.
func IsValidation(err error) bool { return errors.Is(err, ErrValidation) }

// Status is the Wallet lifecycle: active or soft-deleted.
type Status string

const (
	// Currency is the code every amount_minor is expressed in (spec §2.3).
	Currency = "NGN"

	StatusActive  Status = "active"
	StatusDeleted Status = "deleted"
)

// Wallet is one of a User's Wallets.
type Wallet struct {
	ID          string
	UserID      string
	Name        string
	Category    string
	Target      string
	Description string
	Status      Status
}

// Input is the create payload.
type Input struct {
	Name        string
	Category    string
	Target      string
	Description string
}

// AccountName is the Ledger account a Wallet posts through.
func AccountName(walletID string) string { return "WALLET:" + walletID }

// Store persists Wallets and derives their balances from the Ledger.
type Store struct {
	pool   *pgxpool.Pool
	ledger *ledger.Store
}

// NewStore builds a Store over the given pool and Ledger.
func NewStore(pool *pgxpool.Pool, ledgerStore *ledger.Store) *Store {
	return &Store{pool: pool, ledger: ledgerStore}
}

// Create adds a Wallet for the User. The active name must be free.
func (s *Store) Create(ctx context.Context, userID string, in Input) (*Wallet, error) {
	if err := validateInput(in); err != nil {
		return nil, err
	}
	walletID, err := id.New("w_")
	if err != nil {
		return nil, err
	}
	wallet := &Wallet{
		ID:          walletID,
		UserID:      userID,
		Name:        in.Name,
		Category:    in.Category,
		Target:      in.Target,
		Description: in.Description,
		Status:      StatusActive,
	}
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO wallets (id, user_id, name, category, target, description)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		wallet.ID, userID, in.Name, in.Category, in.Target, in.Description); err != nil {
		if isUniqueViolation(err) {
			return nil, ErrDuplicateName
		}
		return nil, fmt.Errorf("wallets: create wallet: %w", err)
	}
	return wallet, nil
}

// Get returns a Wallet including soft-deleted ones; ownership is enforced.
func (s *Store) Get(ctx context.Context, userID, walletID string) (*Wallet, error) {
	wallet := &Wallet{}
	err := s.pool.QueryRow(ctx,
		`SELECT id, user_id, name, category, target, description, status
		 FROM wallets WHERE id = $1 AND user_id = $2`, walletID, userID).
		Scan(&wallet.ID, &wallet.UserID, &wallet.Name, &wallet.Category,
			&wallet.Target, &wallet.Description, &wallet.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("wallets: get wallet: %w", err)
	}
	return wallet, nil
}

// List returns the User's active Wallets, oldest first.
func (s *Store) List(ctx context.Context, userID string) ([]*Wallet, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, user_id, name, category, target, description, status
		 FROM wallets WHERE user_id = $1 AND status = 'active' ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("wallets: list wallets: %w", err)
	}
	defer rows.Close()

	walletsList := []*Wallet{}
	for rows.Next() {
		wallet := &Wallet{}
		if err := rows.Scan(&wallet.ID, &wallet.UserID, &wallet.Name, &wallet.Category,
			&wallet.Target, &wallet.Description, &wallet.Status); err != nil {
			return nil, fmt.Errorf("wallets: scan wallet: %w", err)
		}
		walletsList = append(walletsList, wallet)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("wallets: list wallets: %w", err)
	}
	return walletsList, nil
}

// Update changes a Wallet's mutable fields, still enforcing the unique active
// name. Soft-deleted Wallets cannot be updated.
func (s *Store) Update(ctx context.Context, userID, walletID string, in Input) (*Wallet, error) {
	if err := validateInput(in); err != nil {
		return nil, err
	}
	wallet := &Wallet{}
	err := s.pool.QueryRow(ctx,
		`UPDATE wallets
		 SET name = $3, category = $4, target = $5, description = $6, updated_at = now()
		 WHERE id = $1 AND user_id = $2 AND status = 'active'
		 RETURNING id, user_id, name, category, target, description, status`,
		walletID, userID, in.Name, in.Category, in.Target, in.Description).
		Scan(&wallet.ID, &wallet.UserID, &wallet.Name, &wallet.Category,
			&wallet.Target, &wallet.Description, &wallet.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		// Distinguish "not found" from "name taken" by looking once more.
		if _, lookupErr := s.Get(ctx, userID, walletID); lookupErr != nil {
			return nil, ErrNotFound
		}
		return nil, ErrDuplicateName
	}
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrDuplicateName
		}
		return nil, fmt.Errorf("wallets: update wallet: %w", err)
	}
	return wallet, nil
}

// Delete soft-deletes an active Wallet. It is refused while the derived
// balance is greater than zero: funds must be returned first (spec §7). The
// check and the delete share one transaction under the per-Wallet advisory
// lock, so an Allocation landing mid-check cannot orphan funds.
func (s *Store) Delete(ctx context.Context, userID, walletID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("wallets: begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	lockKey, err := dblock.Key("wallet", walletID)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, lockKey); err != nil {
		return fmt.Errorf("wallets: lock wallet: %w", err)
	}

	var status Status
	err = tx.QueryRow(ctx,
		`SELECT status FROM wallets WHERE id = $1 AND user_id = $2`, walletID, userID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("wallets: load wallet: %w", err)
	}
	if status != StatusActive {
		return ErrNotFound
	}

	var balance int64
	if err := tx.QueryRow(ctx,
		`SELECT COALESCE(SUM(CASE WHEN direction = 'credit' THEN amount_minor ELSE -amount_minor END), 0)
		 FROM ledger_postings WHERE account = $1`, AccountName(walletID)).Scan(&balance); err != nil {
		return fmt.Errorf("wallets: derive balance: %w", err)
	}
	if balance != 0 {
		return fmt.Errorf("%w: balance is %d minor", ErrBalanceNonZero, balance)
	}

	if _, err := tx.Exec(ctx,
		`UPDATE wallets SET status = 'deleted', updated_at = now()
		 WHERE id = $1 AND user_id = $2`, walletID, userID); err != nil {
		return fmt.Errorf("wallets: delete wallet: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("wallets: commit delete: %w", err)
	}
	return nil
}

// Balance returns the Wallet's derived balance (spec §7: no balance column).
func (s *Store) Balance(ctx context.Context, walletID string) (int64, error) {
	return s.ledger.Balance(ctx, AccountName(walletID))
}

func validateInput(in Input) error {
	if in.Name == "" || len(in.Name) > 100 {
		return fmt.Errorf("%w: the wallet name must be 1-100 characters", ErrValidation)
	}
	if len(in.Category) > 50 {
		return fmt.Errorf("%w: the wallet category must be at most 50 characters", ErrValidation)
	}
	if len(in.Target) > 100 {
		return fmt.Errorf("%w: the wallet target must be at most 100 characters", ErrValidation)
	}
	if len(in.Description) > 500 {
		return fmt.Errorf("%w: the wallet description must be at most 500 characters", ErrValidation)
	}
	return nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// Posting sides a Wallet movement can take, aliased from the Ledger.
const (
	Credit = ledger.Credit
	Debit  = ledger.Debit
)

// Posting is one Ledger Posting touching a Wallet, with its journal context.
type Posting struct {
	ID          string
	EntryID     string
	Reference   string
	Description string
	Direction   ledger.Direction
	AmountMinor int64
	Account     string
	CreatedAt   time.Time
}

// Postings lists the Wallet's Ledger Postings oldest first, cursor-paginated
// (spec §16). after == nil starts at the beginning; limit bounds the page.
// Ownership is enforced: another User's Wallet is not found.
func (s *Store) Postings(ctx context.Context, userID, walletID string, after *PostingCursor, limit int) ([]Posting, error) {
	if _, err := s.Get(ctx, userID, walletID); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	query := `SELECT p.id, e.id, e.reference, e.description, p.direction, p.amount_minor, p.account, e.created_at
	 FROM ledger_postings p
	 JOIN journal_entries e ON e.id = p.entry_id
	 WHERE p.account = $1`
	args := []any{AccountName(walletID)}
	if after != nil {
		args = append(args, after.CreatedAt, after.ID)
		query += ` AND (e.created_at, p.id) > ($2, $3)`
	}
	query += ` ORDER BY e.created_at, p.id LIMIT $` + strconv.Itoa(len(args)+1)
	args = append(args, limit)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("wallets: list postings: %w", err)
	}
	defer rows.Close()

	postings := []Posting{}
	for rows.Next() {
		posting := Posting{}
		if err := rows.Scan(&posting.ID, &posting.EntryID, &posting.Reference, &posting.Description,
			&posting.Direction, &posting.AmountMinor, &posting.Account, &posting.CreatedAt); err != nil {
			return nil, fmt.Errorf("wallets: scan posting: %w", err)
		}
		postings = append(postings, posting)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("wallets: list postings: %w", err)
	}
	return postings, nil
}

// PostingCursor is the keyset position a page of Postings ends at.
type PostingCursor struct {
	CreatedAt time.Time
	ID        string
}
