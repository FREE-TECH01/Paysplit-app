package database_test

import (
	"context"
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/database"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

func TestMigrationsApplyToFreshDatabase(t *testing.T) {
	pool, dsn := testutil.Postgres(t)
	ctx := context.Background()

	var service string
	if err := pool.QueryRow(ctx, "SELECT value FROM service_metadata WHERE key = 'service'").Scan(&service); err != nil {
		t.Fatalf("query migrated table: %v", err)
	}
	if service != "paysplit-api" {
		t.Errorf("service_metadata.service = %q, want paysplit-api", service)
	}

	var version int64
	var dirty bool
	if err := pool.QueryRow(ctx, "SELECT version, dirty FROM schema_migrations").Scan(&version, &dirty); err != nil {
		t.Fatalf("query schema_migrations: %v", err)
	}
	if version != 13 {
		t.Errorf("schema version = %d, want 13", version)
	}
	if dirty {
		t.Error("schema is dirty after migration")
	}

	if err := database.Migrate(dsn); err != nil {
		t.Fatalf("second Migrate() error = %v, want it to be a no-op", err)
	}
}
