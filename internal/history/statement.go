package history

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ErrPeriodTooLong reports a statement period longer than twelve months
// (story 85): exports stay fast and bounded.
var ErrPeriodTooLong = errors.New("history: statement period is capped at twelve months")

// ErrInvalidRange reports a statement range whose end is not after its start.
var ErrInvalidRange = errors.New("history: statement range is invalid")

// Statement is a User's Salary Account statement for a date range: the
// opening balance derived from the Ledger, the movements inside the window
// with a running balance, and the closing balance (story 84).
type Statement struct {
	UserID         string
	Account        string
	Currency       string
	From           time.Time
	To             time.Time
	OpeningBalance int64
	ClosingBalance int64
	Movements      []Movement
}

// Movement is one Salary Account movement inside a statement window, with
// the account balance right after it.
type Movement struct {
	ID           string
	Reference    string
	Description  string
	Direction    string
	AmountMinor  int64
	Currency     string
	BalanceAfter int64
	CreatedAt    time.Time
}

// Statement reads the User's Salary Account statement for [From, To). The
// opening balance is the Ledger-derived balance at From, the closing balance
// is the Ledger-derived balance at To, and every movement's running balance
// lands on the closing balance: the export reconciles to the Ledger (story 84,
// ADR 0006). Periods longer than twelve months are refused (story 85).
//
// Movements are windowed by the Journal Entry's creation time while the
// opening and closing balances sum Postings; the two agree because a balanced
// entry and its Postings commit together in one transaction (ADR 0006).
func (s *Store) Statement(ctx context.Context, userID string, from, to time.Time) (*Statement, error) {
	if !to.After(from) {
		return nil, ErrInvalidRange
	}
	if to.After(from.AddDate(1, 0, 0)) {
		return nil, ErrPeriodTooLong
	}

	account := "SALARY_ACCOUNT:" + userID
	statement := &Statement{
		UserID: userID, Account: account, Currency: Currency,
		From: from, To: to, Movements: []Movement{},
	}

	var err error
	if statement.OpeningBalance, err = s.balanceAt(ctx, account, from); err != nil {
		return nil, fmt.Errorf("history: opening balance: %w", err)
	}
	if statement.ClosingBalance, err = s.balanceAt(ctx, account, to); err != nil {
		return nil, fmt.Errorf("history: closing balance: %w", err)
	}

	rows, err := s.pool.Query(ctx,
		`SELECT e.id, e.reference, e.description, e.created_at,
		        SUM(CASE WHEN p.direction = 'debit' THEN p.amount_minor ELSE -p.amount_minor END)
		 FROM journal_entries e
		 JOIN ledger_postings p ON p.entry_id = e.id AND p.account = $1
		 WHERE e.created_at >= $2 AND e.created_at < $3
		 GROUP BY e.id, e.reference, e.description, e.created_at
		 ORDER BY e.created_at, e.id`,
		account, from, to)
	if err != nil {
		return nil, fmt.Errorf("history: statement movements: %w", err)
	}
	defer rows.Close()

	running := statement.OpeningBalance
	for rows.Next() {
		var movement Movement
		var net int64
		if err := rows.Scan(&movement.ID, &movement.Reference, &movement.Description,
			&movement.CreatedAt, &net); err != nil {
			return nil, fmt.Errorf("history: scan movement: %w", err)
		}
		// Positive net is money leaving the Salary Account.
		if net >= 0 {
			movement.Direction = DirectionOut
			running -= net
		} else {
			movement.Direction = DirectionIn
			running += -net
		}
		movement.AmountMinor = abs64(net)
		movement.Currency = Currency
		movement.BalanceAfter = running
		statement.Movements = append(statement.Movements, movement)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("history: statement movements: %w", err)
	}
	return statement, nil
}

// balanceAt is the Ledger-derived balance of an account at a moment: credits
// minus debits recorded strictly before it (ADR 0006).
func (s *Store) balanceAt(ctx context.Context, account string, at time.Time) (int64, error) {
	var balance int64
	err := s.pool.QueryRow(ctx,
		`SELECT COALESCE(SUM(CASE WHEN direction = 'credit' THEN amount_minor ELSE -amount_minor END), 0)
		 FROM ledger_postings WHERE account = $1 AND created_at < $2`,
		account, at).Scan(&balance)
	if err != nil {
		return 0, err
	}
	return balance, nil
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
