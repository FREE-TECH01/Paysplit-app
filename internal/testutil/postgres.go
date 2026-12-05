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
