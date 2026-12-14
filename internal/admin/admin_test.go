package admin

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/auth"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

// TestEnsureSeededInsertsAndDoesNotOverwriteOnConflict proves the seeded admin
// password is written on insert only: a later restart with ADMIN_PASSWORD set
// never overwrites a password changed through the API.
func TestEnsureSeededInsertsAndDoesNotOverwriteOnConflict(t *testing.T) {
	pool, _ := testutil.Postgres(t)
	ctx := t.Context()

	const email = "admin@example.com"
	const password = "AdminPass12345"

	// Insert path: a new admin is created and reports that it inserted a row.
	created, err := EnsureSeeded(ctx, pool, email, password)
	if err != nil {
		t.Fatalf("EnsureSeeded() error = %v", err)
	}
	if !created {
		t.Fatal("created = false, want true for a new admin")
	}

	// The seeded password verifies against the stored hash.
	if err := assertPassword(t, pool, email, password); err != nil {
		t.Fatalf("seeded password: %v", err)
	}

	// Conflict path: re-seeding with a different password must not overwrite it.
	const newPassword = "DifferentPass12345"
	createdAgain, err := EnsureSeeded(ctx, pool, email, newPassword)
	if err != nil {
		t.Fatalf("EnsureSeeded() error = %v", err)
	}
	if createdAgain {
		t.Errorf("createdAgain = true, want false on conflict (no new row inserted)")
	}
	// The original password still verifies: the hash was not overwritten.
	if err := assertPassword(t, pool, email, password); err != nil {
		t.Fatalf("password after re-seed: %v", err)
	}
	// The new password does not verify.
	if err := assertPasswordRejected(t, pool, email, newPassword); err != nil {
		t.Fatalf("new password rejection: %v", err)
	}
}

func hashFor(t *testing.T, pool *pgxpool.Pool, email string) string {
	t.Helper()
	var hash string
	if err := pool.QueryRow(context.Background(),
		`SELECT password_hash FROM users WHERE email = $1`, email).Scan(&hash); err != nil {
		t.Fatalf("read password hash: %v", err)
	}
	return hash
}

func assertPassword(t *testing.T, pool *pgxpool.Pool, email, password string) error {
	t.Helper()
	ok, err := auth.VerifyPassword(hashFor(t, pool, email), password)
	if err != nil {
		return err
	}
	if !ok {
		return errPasswordMismatch
	}
	return nil
}

func assertPasswordRejected(t *testing.T, pool *pgxpool.Pool, email, password string) error {
	t.Helper()
	ok, err := auth.VerifyPassword(hashFor(t, pool, email), password)
	if err != nil {
		return err
	}
	if ok {
		return errPasswordUnexpectedlyAccepted
	}
	return nil
}

var errPasswordMismatch = errSentinel("password does not verify")
var errPasswordUnexpectedlyAccepted = errSentinel("unexpected password accepted")

type errSentinel string

func (e errSentinel) Error() string { return string(e) }
