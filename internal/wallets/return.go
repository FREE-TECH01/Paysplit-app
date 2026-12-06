package wallets

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/id"
	"github.com/FREE-TECH01/Paysplit-app/internal/ledger"
)

// ErrInsufficientFunds reports a return larger than the derived balance.
var ErrInsufficientFunds = errors.New("wallets: return exceeds the wallet balance")

// ErrDuplicateReturn reports a return already executed for this User and
// idempotency key: the database backstop behind the Idempotency-Key middleware.
var ErrDuplicateReturn = errors.New("wallets: a return with this idempotency key already completed")

// WalletReturn is one completed move of Wallet funds back to the Salary
// Account.
type WalletReturn struct {
	ID             string
	UserID         string
	WalletID       string
	AmountMinor    int64
	Status         string
	IdempotencyKey string
	CreatedAt      time.Time
}

// Return moves amountMinor from the Wallet to the User's Salary Account as an
// internal Ledger move, recording the return in the same transaction. The
// per-Wallet advisory lock serialises returns so the balance check cannot be
// raced, and the unique User and idempotency key pair makes a repeated key a
// no-op even if the middleware layer is bypassed.
func (s *Store) Return(ctx context.Context, userID, walletID, idempotencyKey string, amountMinor int64) (*WalletReturn, error) {
	if userID == "" || walletID == "" || idempotencyKey == "" {
		return nil, fmt.Errorf("%w: user, wallet, and idempotency key are required", ErrValidation)
	}
	if amountMinor <= 0 {
		return nil, fmt.Errorf("%w: the return amount must be positive", ErrValidation)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("wallets: begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	lockKey, err := advisoryKey(walletID)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, lockKey); err != nil {
		return nil, fmt.Errorf("wallets: lock wallet: %w", err)
	}

	var status Status
	err = tx.QueryRow(ctx,
		`SELECT status FROM wallets WHERE id = $1 AND user_id = $2`, walletID, userID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("wallets: load wallet: %w", err)
	}
	if status != StatusActive {
		return nil, fmt.Errorf("%w: the wallet is deleted", ErrValidation)
	}

	var balance int64
	if err := tx.QueryRow(ctx,
		`SELECT COALESCE(SUM(CASE WHEN direction = 'credit' THEN amount_minor ELSE -amount_minor END), 0)
		 FROM ledger_postings WHERE account = $1`, AccountName(walletID)).Scan(&balance); err != nil {
		return nil, fmt.Errorf("wallets: derive balance: %w", err)
	}
	if amountMinor > balance {
		return nil, fmt.Errorf("%w: balance is %d minor, requested %d", ErrInsufficientFunds, balance, amountMinor)
	}

	returnID, err := id.New("wr_")
	if err != nil {
		return nil, err
	}
	tag, err := tx.Exec(ctx,
		`INSERT INTO wallet_returns (id, user_id, wallet_id, amount_minor, idempotency_key)
		 VALUES ($1, $2, $3, $4, $5) ON CONFLICT (user_id, idempotency_key) DO NOTHING`,
		returnID, userID, walletID, amountMinor, idempotencyKey)
	if err != nil {
		return nil, fmt.Errorf("wallets: record return: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrDuplicateReturn
	}

	// The Wallet Return posting rule (spec §8): WALLET debited, SALARY_ACCOUNT
	// credited. The reference carries the business identifier that makes the
	// move replay-detectable.
	if err := ledger.PostIn(ctx, tx, ledger.Entry{
		Reference:   "wallet-return:" + returnID,
		Description: "Wallet return to salary account",
		Postings: []ledger.Posting{
			{Account: AccountName(walletID), Direction: ledger.Debit, AmountMinor: amountMinor},
			{Account: "SALARY_ACCOUNT:" + userID, Direction: ledger.Credit, AmountMinor: amountMinor},
		},
	}); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("wallets: commit return: %w", err)
	}
	return &WalletReturn{
		ID:             returnID,
		UserID:         userID,
		WalletID:       walletID,
		AmountMinor:    amountMinor,
		Status:         "completed",
		IdempotencyKey: idempotencyKey,
		CreatedAt:      time.Now().UTC(),
	}, nil
}

// advisoryKey derives a stable lock key from the wallet id.
func advisoryKey(walletID string) (int64, error) {
	sum := sha256.Sum256([]byte("wallet:" + walletID))
	key := int64(binary.BigEndian.Uint64(sum[:8]))
	if key < 0 {
		key = -key
	}
	if key == 0 {
		key = 1
	}
	return key, nil
}
