// Package history projects the Ledger into a User-facing transaction history:
// paginated, filterable movements, a detail view for one movement, and CSV
// statements with opening and closing balances that reconcile to the Ledger
// (issue 14, ADR 0006). The Ledger stays the only source of truth; nothing
// here writes.
package history

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrNotFound reports a transaction that does not exist for the requesting
// User: another User's movement does not exist for them.
var ErrNotFound = errors.New("history: transaction not found")

// Currency is the platform's single currency; every amount is integer kobo.
const Currency = "NGN"

// Kind names the business event a transaction's Ledger reference carries.
const (
	KindSalaryReceipt    = "salary_receipt"
	KindTransfer         = "transfer"
	KindWalletAllocation = "wallet_allocation"
	KindWalletReturn     = "wallet_return"
	KindProviderFee      = "provider_fee"
	KindOther            = "other"
)

// Direction is a movement's direction from the User's point of view.
const (
	DirectionIn  = "in"
	DirectionOut = "out"
)

// Transaction is one Journal Entry projected for the User: the movement their
// money made, with the business context (status, provider reference) that
// makes it readable.
type Transaction struct {
	ID                string
	Kind              string
	Reference         string
	Description       string
	Direction         string
	AmountMinor       int64
	Currency          string
	Source            string
	Destination       string
	Status            string
	ProviderReference string
	CreatedAt         time.Time
}

// CreatedAtUTC renders the movement's moment in the platform's single
// display zone: RFC 3339 UTC (spec §16).
func (t *Transaction) CreatedAtUTC() time.Time { return t.CreatedAt.UTC() }

// Cursor is the keyset position a page ends with: the entry's creation time
// and ID, which together order history deterministically.
type Cursor struct {
	CreatedAt time.Time
	ID        string
}

// Filter narrows a history page. From is inclusive, To exclusive.
type Filter struct {
	From      *time.Time
	To        *time.Time
	Direction string
}

// Store reads the transaction history over a pool.
type Store struct {
	pool pgxQueryer
}

// NewStore builds a Store over a pool.
func NewStore(pool pgxQueryer) *Store { return &Store{pool: pool} }

// pgxQueryer is the read surface the history projection needs.
type pgxQueryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// ownsAccount is the SQL predicate for an account a User owns: their Salary
// Account, or a Wallet that belongs to them.
const ownsAccount = `(p.account = 'SALARY_ACCOUNT:' || $1
	OR (p.account LIKE 'WALLET:%' AND EXISTS (
		SELECT 1 FROM wallets w WHERE 'WALLET:' || w.id = p.account AND w.user_id = $1)))`

// netSalary and netUser are the two aggregates the movement's direction and
// amount are computed over: the net across the User's Salary Account postings
// (positive is money leaving), and the net across all of the User's postings
// as the fallback for entries with no Salary Account side. A wallet
// allocation moves money between two accounts the User owns, so the Salary
// Account side is what the movement is measured by.
const (
	netSalary   = `SUM(CASE WHEN p.direction = 'debit' THEN p.amount_minor ELSE -p.amount_minor END) FILTER (WHERE p.account = 'SALARY_ACCOUNT:' || $1)`
	netUser     = `SUM(CASE WHEN p.direction = 'debit' THEN p.amount_minor ELSE -p.amount_minor END)`
	movementNet = `COALESCE(NULLIF(` + netSalary + `, 0), ` + netUser + `)`
)

// transactionSelect is the grouped projection: one row per Journal Entry that
// touches a User-owned account, with the movement's direction and amount, the
// entry's source and destination accounts, and the business context (Transfer
// status or Salary Payment provider reference) joined by Ledger reference
// convention.
const transactionSelect = `
SELECT e.id, e.reference, e.description, e.created_at,
       sides.source_account, sides.destination_account,
       COALESCE(tr.status, 'posted'),
       COALESCE(NULLIF(tr.provider_reference, ''), sp.provider_reference, ''),
       CASE WHEN ` + movementNet + ` >= 0 THEN 'out' ELSE 'in' END AS direction,
       ABS(` + movementNet + `) AS amount_minor
FROM journal_entries e
JOIN ledger_postings p ON p.entry_id = e.id AND ` + ownsAccount + `
LEFT JOIN LATERAL (
	SELECT string_agg(account, ',' ORDER BY account) FILTER (WHERE direction = 'debit') AS source_account,
	       string_agg(account, ',' ORDER BY account) FILTER (WHERE direction = 'credit') AS destination_account
	FROM ledger_postings WHERE entry_id = e.id
) sides ON TRUE
LEFT JOIN LATERAL (
	SELECT t.status, t.provider_reference
	FROM transfers t
	WHERE t.user_id = $1 AND e.reference LIKE 'transfer-%'
	  AND split_part(e.reference, ':', 2) = t.id
) tr ON TRUE
LEFT JOIN LATERAL (
	SELECT pay.provider_reference
	FROM salary_payments pay
	WHERE pay.user_id = $1 AND e.reference LIKE 'salary-receipt:%'
	  AND split_part(e.reference, ':', 3) = pay.provider_reference
) sp ON TRUE
WHERE EXISTS (SELECT 1 FROM ledger_postings p2 WHERE p2.entry_id = e.id AND ` + ownsAccount + `)
GROUP BY e.id, e.reference, e.description, e.created_at,
         sides.source_account, sides.destination_account, tr.status, tr.provider_reference, sp.provider_reference
`

// Transactions lists the User's movements oldest first, by keyset cursor
// (spec §16, story 81).
func (s *Store) Transactions(ctx context.Context, userID string, f Filter, after *Cursor, limit int) ([]Transaction, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	query := "SELECT h.* FROM (" + transactionSelect + ") h WHERE TRUE"
	args := []any{userID}
	add := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	if f.From != nil {
		query += " AND h.created_at >= " + add(*f.From)
	}
	if f.To != nil {
		query += " AND h.created_at < " + add(*f.To)
	}
	if f.Direction == DirectionIn || f.Direction == DirectionOut {
		query += " AND h.direction = " + add(f.Direction)
	}
	if after != nil {
		query += " AND (h.created_at, h.id) > (" + add(after.CreatedAt) + ", " + add(after.ID) + ")"
	}
	query += " ORDER BY h.created_at, h.id LIMIT " + strconv.Itoa(limit)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("history: list transactions: %w", err)
	}
	defer rows.Close()

	transactions := []Transaction{}
	for rows.Next() {
		tr, err := scanTransaction(rows)
		if err != nil {
			return nil, err
		}
		transactions = append(transactions, tr)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("history: list transactions: %w", err)
	}
	return transactions, nil
}

// Transaction reads one movement for the User who owns it. Another User's
// movement does not exist for them (story 81).
func (s *Store) Transaction(ctx context.Context, userID, transactionID string) (*Transaction, error) {
	query := "SELECT h.* FROM (" + transactionSelect + ") h WHERE h.id = $2"
	row := s.pool.QueryRow(ctx, query, userID, transactionID)
	tr, err := scanTransaction(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("history: read transaction: %w", err)
	}
	return &tr, nil
}

// scanTransaction reads one projected row; kind and currency are derived in
// Go, direction and amount come from the SQL projection.
func scanTransaction(row pgx.Row) (Transaction, error) {
	var tr Transaction
	err := row.Scan(&tr.ID, &tr.Reference, &tr.Description, &tr.CreatedAt,
		&tr.Source, &tr.Destination, &tr.Status, &tr.ProviderReference,
		&tr.Direction, &tr.AmountMinor)
	if err != nil {
		return tr, err
	}
	tr.Kind = kindOf(tr.Reference)
	tr.Currency = Currency
	return tr, nil
}

// kindOf names the business event a Ledger reference carries. References are
// derived from the business event by convention (spec §9).
func kindOf(reference string) string {
	switch {
	case strings.HasPrefix(reference, "salary-receipt:"):
		return KindSalaryReceipt
	case strings.HasPrefix(reference, "transfer-"):
		return KindTransfer
	case strings.HasPrefix(reference, "wallet-allocation:"):
		return KindWalletAllocation
	case strings.HasPrefix(reference, "wallet-return:"):
		return KindWalletReturn
	case strings.HasPrefix(reference, "provider-fee"):
		return KindProviderFee
	default:
		return KindOther
	}
}
