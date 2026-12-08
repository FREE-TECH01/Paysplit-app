// Package testutil contains helpers shared by integration tests.
package testutil

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/database"
)

// Postgres creates an isolated schema in the database named by
// TEST_DATABASE_URL (or DATABASE_URL), applies the embedded migrations to it,
// and returns a pool scoped to that schema. The schema is dropped on cleanup.
//
// Tests are skipped when no database URL is configured, so unit-test runs do not
// need PostgreSQL. CI always sets TEST_DATABASE_URL.
func Postgres(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()

	baseDSN := os.Getenv("TEST_DATABASE_URL")
	if baseDSN == "" {
		baseDSN = os.Getenv("DATABASE_URL")
	}
	if baseDSN == "" {
		t.Skip("TEST_DATABASE_URL is not set; skipping PostgreSQL integration test")
	}
	pool, dsn := postgres(t, baseDSN)
	return pool, dsn
}

// postgres opens the isolated schema the tests run in. It is the one body both
// Postgres and PostgresIfConfigured go through, so the two cannot drift about
// what a configured database actually gets.
func postgres(t *testing.T, baseDSN string) (*pgxpool.Pool, string) {
	t.Helper()

	ctx := context.Background()
	admin, err := pgx.Connect(ctx, baseDSN)
	if err != nil {
		t.Fatalf("connect to test database: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close(context.Background()) })

	schema := "test_" + randomSuffix(t)
	identifier := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+identifier); err != nil {
		t.Fatalf("create test schema %s: %v", schema, err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP SCHEMA "+identifier+" CASCADE")
	})

	dsn, err := withSearchPath(baseDSN, schema)
	if err != nil {
		t.Fatalf("build test schema connection string: %v", err)
	}

	if err := database.Migrate(dsn); err != nil {
		t.Fatalf("migrate test schema: %v", err)
	}

	pool, err := database.Open(ctx, dsn, 4)
	if err != nil {
		t.Fatalf("open test schema pool: %v", err)
	}
	t.Cleanup(pool.Close)

	return pool, dsn
}

// UnconnectedPool returns a lazy pool that opens no connection, for tests that
// need a *pgxpool.Pool to construct a component but never query through it.
//
// The distinction that matters is between a component that takes a pool and one
// that reads from it. Constructing a store only holds the handle; pgxpool dials
// on first use. A test that walks a router's mounted routes therefore needs the
// handle and not a server, and skipping such a test because no PostgreSQL is
// configured hides a defect in the check rather than an absence of a database.
func UnconnectedPool(t *testing.T) *pgxpool.Pool {
	t.Helper()

	config, err := pgxpool.ParseConfig("postgres://postgres@127.0.0.1:1/paysplit?connect_timeout=1")
	if err != nil {
		t.Fatalf("parse unconnected pool config: %v", err)
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatalf("create unconnected pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// PoolWithoutServer returns a lazy pool pointed at a closed port. It is used to
// exercise readiness when PostgreSQL is unavailable without waiting long.
func PoolWithoutServer(t *testing.T) *pgxpool.Pool {
	t.Helper()

	config, err := pgxpool.ParseConfig("postgres://postgres@127.0.0.1:1/paysplit?connect_timeout=1")
	if err != nil {
		t.Fatalf("parse unreachable pool config: %v", err)
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		t.Fatalf("create unreachable pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func withSearchPath(dsn, schema string) (string, error) {
	parsed, err := url.Parse(dsn)
	if err != nil {
		return "", err
	}
	query := parsed.Query()
	query.Set("search_path", schema)
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

func randomSuffix(t *testing.T) string {
	t.Helper()
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatalf("generate schema suffix: %v", err)
	}
	return hex.EncodeToString(buf[:])
}
