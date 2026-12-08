package database_test

import (
	"strings"
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

// Migration 000019 creates a unique index over (Split Rule, Salary Payment).
// An environment that already holds two funded Allocations for one pair fails
// there with a bare unique violation, which names neither the pairs nor what
// to do about them and leaves the deploy stuck. The check migration 000019
// runs first has to say what to fix.
//
// The check is a function so that an operator can re-run it by hand after
// remediating, and so it can be exercised here against rows that the index
// would otherwise refuse to let exist.
func TestDuplicateFundingIsNamedBeforeTheBackstopIsClaimed(t *testing.T) {
	pool, _ := testutil.Postgres(t)

	seedDuplicateFunding(t, pool)

	err := assertSingleFunding(t, pool)
	if err == nil {
		t.Fatal("the single-funding check passed with two funded Allocations for one pair")
	}
	message := err.Error()
	for _, want := range []string{
		"rule_dup", // the offending Split Rule
		"sp_dup",   // the offending Salary Payment
		"al_first", // the Allocations that have to be resolved
		"al_second",
		"2", // how many fundings the pair holds
	} {
		if !strings.Contains(message, want) {
			t.Errorf("check error %q does not name %q", message, want)
		}
	}
	if !strings.Contains(strings.ToLower(message), "scripts/") {
		t.Errorf("check error %q does not point at the remediation script", message)
	}
}

// A pair with a single funding is the normal shape and must not be refused, or
// the migration fails on every healthy environment.
func TestASingleFundingPassesTheCheck(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	ctx := t.Context()

	seedDuplicateFunding(t, pool)
	if _, err := pool.Exec(ctx, `DELETE FROM split_allocations WHERE id = 'al_second'`); err != nil {
		t.Fatalf("remove the second funding: %v", err)
	}

	if err := assertSingleFunding(t, pool); err != nil {
		t.Errorf("single-funding check error = %v, want it to pass", err)
	}
}
