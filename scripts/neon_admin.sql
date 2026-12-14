-- ============================================================================
-- scripts/neon_admin.sql
-- Operational SQL for PaySplit on Neon (or any PostgreSQL).
--
-- PURPOSE: Delete every ROW from every table, but KEEP the database
-- structure intact (tables, columns, indexes, foreign keys, relationships).
-- After running, you have a fresh database with ready, empty tables.
--
-- READ BEFORE RUNNING:
--   * This is destructive: all data in all tables is removed and cannot be
--     undone without a backup.
--   * Connect with:  psql "$DATABASE_URL" -f scripts/neon_admin.sql
--     Get DATABASE_URL from your Neon project dashboard → Connection details.
--     Neon requires sslmode=require (not disable).
--   * NEVER paste your DATABASE_URL (or its password) into this file, and
--     never commit it.
--   * Take a Neon backup / branch before running on a real branch.
-- ============================================================================

-- ----------------------------------------------------------------------------
-- 0. SAFETY CHECK — row counts before anything is deleted
-- ----------------------------------------------------------------------------
SELECT
  schemaname,
  relname AS table_name,
  n_tup_ins - n_tup_del AS approx_live_rows_before
FROM pg_stat_user_tables
WHERE schemaname = 'public'
ORDER BY relname;

-- Total user rows before (sanity check)
SELECT COUNT(*) AS users_before FROM users;

-- ----------------------------------------------------------------------------
-- 1. VISUALIZE — list every table in the public schema (structure is kept)
-- ----------------------------------------------------------------------------
SELECT table_name
FROM information_schema.tables
WHERE table_schema = 'public'
  AND table_type = 'BASE TABLE'
ORDER BY table_name;

-- Columns of the users table (so you can confirm the entity survives)
SELECT
  column_name,
  data_type,
  is_nullable,
  column_default
FROM information_schema.columns
WHERE table_name = 'users'
ORDER BY ordinal_position;

-- Every foreign key that points at `users` (relationships are kept)
SELECT
  tc.table_name            AS child_table,
  kcu.column_name          AS child_column,
  ccu.table_name           AS parent_table,
  ccu.column_name          AS parent_column,
  rc.delete_rule           AS on_delete_rule
FROM information_schema.table_constraints tc
JOIN information_schema.key_column_usage kcu
  ON tc.constraint_name = kcu.constraint_name
JOIN information_schema.constraint_column_usage ccu
  ON ccu.constraint_name = tc.constraint_name
JOIN information_schema.referential_constraints rc
  ON rc.constraint_name = tc.constraint_name
WHERE tc.constraint_type = 'FOREIGN KEY'
  AND ccu.table_name = 'users'
ORDER BY tc.table_name;

-- ----------------------------------------------------------------------------
-- 2. WIPE — delete ALL ROWS from every table, keep the structure
-- ----------------------------------------------------------------------------
-- TRUNCATE removes all rows but does NOT drop tables, columns, indexes, or
-- foreign keys. CASCADE handles tables that reference each other, so the
-- order does not matter. RESTART IDENTITY resets any serial/identity columns.
--
-- Uncomment the next line ONLY when you are certain you want to empty every
-- table. Take a Neon branch/backup first.
--
-- TRUNCATE
--   service_metadata,
--   users,
--   email_verification_tokens,
--   sessions,
--   outbox,
--   security_alerts,
--   session_refresh_token_history,
--   password_reset_tokens,
--   notifications,
--   kyc_verifications,
--   kyc_states,
--   salary_accounts,
--   salary_payments,
--   salary_payment_events,
--   wallets,
--   wallet_returns,
--   beneficiaries,
--   split_rules,
--   split_executions,
--   split_allocations,
--   transfers,
--   payment_webhook_events,
--   reconciliation_issues,
--   notification_preferences,
--   salary_payins,
--   audit_logs,
--   jobs
-- CASCADE RESTART IDENTITY;

-- Re-check after you uncomment and run the truncate above:
-- SELECT COUNT(*) AS users_after FROM users;
-- SELECT relname, n_tup_ins - n_tup_del AS approx_live_rows_after
--   FROM pg_stat_user_tables WHERE schemaname = 'public' ORDER BY relname;

-- ============================================================================
