// Package ledger implements the Ledger: append-only Journal Entries whose
// Postings balance, and balances derived by summing Postings (ADR 0006).
package ledger

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/id"
)

// ErrUnbalanced reports a Journal Entry whose debits and credits differ.
var ErrUnbalanced = errors.New("ledger: journal entry does not balance")

// Direction is the side of an account a Posting is written to.
type Direction string

const (
	Debit  Direction = "debit"
	Credit Direction = "credit"
)

// Posting is one debit or credit line in a Journal Entry.
type Posting struct {
	Account     string
	Direction   Direction
	AmountMinor int64
}

// Entry is a balanced set of Postings for one financial event. Reference is the
// business identifier that makes replay detectable.
type Entry struct {
	Reference   string
	Description string
	Postings    []Posting
}

// Store posts Journal Entries and derives balances.
type Store struct {
	pool *pgxpool.Pool
}

// NewStore builds a Store over the given pool.
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// Post writes a Journal Entry with its Postings in its own transaction. The
// deferred balance check runs at commit.
func (s *Store) Post(ctx context.Context, entry Entry) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("ledger: begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := PostIn(ctx, tx, entry); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("ledger: commit journal entry: %w", err)
	}
	return nil
}

// PostIn writes a Journal Entry inside a transaction the caller owns, so a
// business record and its journal entry commit together or not at all.
func PostIn(ctx context.Context, tx pgx.Tx, entry Entry) error {
	if err := entry.validate(); err != nil {
		return err
	}

	entryID, err := id.New("je_")
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO journal_entries (id, reference, description) VALUES ($1, $2, $3)`,
		entryID, entry.Reference, entry.Description); err != nil {
		return fmt.Errorf("ledger: insert journal entry: %w", err)
	}

	for _, posting := range entry.Postings {
		postingID, err := id.New("lp_")
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO ledger_postings (id, entry_id, account, direction, amount_minor)
			 VALUES ($1, $2, $3, $4, $5)`,
			postingID, entryID, posting.Account, string(posting.Direction), posting.AmountMinor); err != nil {
			return fmt.Errorf("ledger: insert posting: %w", err)
		}
	}
	return nil
}

// Balance returns the derived balance of an account as credits minus debits.
// There is no mutable balance column (ADR 0006).
func (s *Store) Balance(ctx context.Context, account string) (int64, error) {
	var balance int64
	err := s.pool.QueryRow(ctx,
		`SELECT COALESCE(SUM(CASE WHEN direction = 'credit' THEN amount_minor ELSE -amount_minor END), 0)
		 FROM ledger_postings WHERE account = $1`, account).Scan(&balance)
	if err != nil {
		return 0, fmt.Errorf("ledger: derive balance: %w", err)
	}
	return balance, nil
}

// validate rejects an entry that cannot balance before it reaches the database.
func (e Entry) validate() error {
	if e.Reference == "" {
		return fmt.Errorf("%w: a business reference is required", ErrUnbalanced)
	}
	if len(e.Postings) < 2 {
		return fmt.Errorf("%w: an entry needs at least two postings", ErrUnbalanced)
	}
	var net int64
	for _, posting := range e.Postings {
		if posting.Account == "" {
			return fmt.Errorf("%w: a posting needs an account", ErrUnbalanced)
		}
		if posting.AmountMinor <= 0 {
			return fmt.Errorf("%w: amounts must be positive", ErrUnbalanced)
		}
		switch posting.Direction {
		case Debit:
			net += posting.AmountMinor
		case Credit:
			net -= posting.AmountMinor
		default:
			return fmt.Errorf("%w: unknown direction %q", ErrUnbalanced, posting.Direction)
		}
	}
	if net != 0 {
		return fmt.Errorf("%w: debits and credits differ by %d minor", ErrUnbalanced, net)
	}
	return nil
}
