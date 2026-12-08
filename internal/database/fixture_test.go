package database_test

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// assertSingleFunding runs the check migration 000019 runs before it builds
// the one-funding index. It is the same call the migration makes, so what these
// tests measure is the check the deploy actually runs.
func assertSingleFunding(t *testing.T, pool *pgxpool.Pool) error {
	t.Helper()
	_, err := pool.Exec(t.Context(), `SELECT split_allocations_assert_single_funding()`)
	return err
}

// seedDuplicateFunding writes the state that stops migration 000019: one
// Split Rule funded twice against one Salary Payment, through two Split
// Executions, which is what two Run Now calls that both got past the advisory
// lock leave behind.
func seedDuplicateFunding(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := t.Context()

	// The index is what stops these rows in a healthy environment. Dropping it
	// is how an environment ends up holding them, and it has to go before the
	// rows can be written at all.
	if _, err := pool.Exec(ctx, `DROP INDEX split_allocations_one_funding_idx`); err != nil {
		t.Fatalf("drop funding index: %v", err)
	}

	statements := []struct {
		name string
		sql  string
	}{
		{"user", `INSERT INTO users (id, first_name, last_name, email, password_hash)
		 VALUES ('u_dup', 'Ada', 'L', 'ada-dup@example.com', 'hash')`},
		{"wallet", `INSERT INTO wallets (id, user_id, name) VALUES ('w_dup', 'u_dup', 'Wallet')`},
		{"rule", `INSERT INTO split_rules
		 (id, user_id, name, destination_type, destination_id, method,
		  amount_minor, basis_points, priority, status)
		 VALUES ('rule_dup', 'u_dup', 'Rent', 'wallet', 'w_dup', 'fixed',
		  30000, NULL, 1, 'active')`},
		{"payment", `INSERT INTO salary_payments
		 (id, user_id, provider, provider_reference, pay_cycle, amount_minor,
		  allocated_minor, remaining_minor, occurred_at)
		 VALUES ('sp_dup', 'u_dup', 'paystack', 'sp_dup', '2026-01', 100000, 0, 100000, now())`},
		{"execution first", `INSERT INTO split_executions
		 (id, salary_payment_id, user_id, trigger_kind, base_amount_minor, currency, status)
		 VALUES ('se_first', 'sp_dup', 'u_dup', 'manual', 100000, 'NGN', 'pending')`},
		{"execution second", `INSERT INTO split_executions
		 (id, salary_payment_id, user_id, trigger_kind, base_amount_minor, currency, status)
		 VALUES ('se_second', 'sp_dup', 'u_dup', 'manual', 100000, 'NGN', 'pending')`},
		{"allocation first", `INSERT INTO split_allocations
		 (id, split_execution_id, split_rule_id, user_id, ordinal, rule_name,
		  destination_type, destination_id, method, fixed_minor, basis_points,
		  priority, requested_amount_minor, allocated_amount_minor, status, skip_reason)
		 VALUES ('al_first', 'se_first', 'rule_dup', 'u_dup', 1, 'Rent', 'wallet', 'w_dup',
		  'fixed', 30000, NULL, 1, 30000, 30000, 'success', '')`},
		{"allocation second", `INSERT INTO split_allocations
		 (id, split_execution_id, split_rule_id, user_id, ordinal, rule_name,
		  destination_type, destination_id, method, fixed_minor, basis_points,
		  priority, requested_amount_minor, allocated_amount_minor, status, skip_reason)
		 VALUES ('al_second', 'se_second', 'rule_dup', 'u_dup', 1, 'Rent', 'wallet', 'w_dup',
		  'fixed', 30000, NULL, 1, 30000, 30000, 'success', '')`},
	}

	for _, statement := range statements {
		if _, err := pool.Exec(ctx, statement.sql); err != nil {
			t.Fatalf("seed %s: %v", statement.name, err)
		}
	}
}
