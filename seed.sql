-- seed.sql: Population of the database with demo data for development and demos.
-- Run: psql -1 -f seed.sql DATABASE_URL
--
-- This script assumes migrations have already been applied.
-- It inserts test users, beneficiaries, split rules, and salary payments.
-- Idempotent: safe to re-run; uses ON CONFLICT where possible.

-- Connect as a superuser or a user with sufficient privileges.
-- Set DATABASE_URL environment variable before running.

-- ==================================----------------------
-- 1. Seed test users (unverified, KYC not started)
-- ==================================----------------------

-- User 1: Ada (Nigeria, BVN)
DO $$
DECLARE
  v_user_id TEXT := 'user_ada';
  v_email TEXT := 'ada@paysplit.test';
BEGIN
  -- Insert user if not exists (password hash is fixed for demo)
  INSERT INTO users (id, first_name, last_name, email, password_hash, role, email_verified_at)
    VALUES (v_user_id, 'Ada', 'Lovelace', v_email,
      '$argon2id$v=19$m=19*t=2*p=1$ salt $hash', 'user', now())
    ON CONFLICT (email) DO NOTHING;

  -- Ensure KYC state is "not_started"
  INSERT INTO kyc_states (user_id, status, failure_reason, attempts, provider_reference)
    VALUES (v_user_id, 'not_started', '', 0, '')
    ON CONFLICT (user_id) DO UPDATE SET
      status = EXCLUDED.status, failure_reason = EXCLUDED.failure_reason,
      attempts = EXCLUDED.attempts, provider_reference = EXCLUDED.provider_reference;

  -- Ensure no salary account exists yet
  INSERT INTO salary_accounts (user_id, status, failure_reason)
    VALUES (v_user_id, 'pending', '')
    ON CONFLICT (user_id) DO NOTHING;

  -- Create a beneficiary for Ada
  INSERT INTO beneficiaries (id, user_id, name, category, bank_code, bank_name, account_number_enc, account_number_masked, account_name, narration, status)
    VALUES ('ben_ada_001', v_user_id, 'Chidi Okafor', 'Family', '001',
      ENC('0123456789'), '*****6789', 'CHIDI OKAFOR', 'Rent', 'active')
    ON CONFLICT (user_id, id) DO UPDATE SET
      account_number_enc = EXCLUDED.account_number_enc,
      account_number_masked = EXCLUDED.account_number_masked,
      account_name = EXCLUDED.account_name,
      narration = EXCLUDED.narration, updated_at = now();

  -- Create a split rule: fixed 100,000 kobo to beneficiary
  INSERT INTO split_rules (id, user_id, name, destination_type, destination_id, method, amount_minor, basis_points, priority, status)
    VALUES ('sr_ada_001', v_user_id, 'Rent to Chidi', 'beneficiary', 'ben_ada_001', 'fixed', 100000, 0, 1, 'active')
    ON CONFLICT (user_id, id) DO UPDATE SET
      name = EXCLUDED.name, method = EXCLUDED.method, amount_minor = EXCLUDED.amount_minor,
      basis_points = EXCLUDED.basis_points, priority = EXCLUDED.priority, updated_at = now();

  -- Create a split rule: fixed 200,000 kobo to wallet (we'll create wallet next)
  INSERT INTO split_rules (id, user_id, name, destination_type, destination_id, method, amount_minor, basis_points, priority, status)
    VALUES ('sr_ada_002', v_user_id, 'Savings Wallet', 'wallet', 'wallet_ada_001', 'fixed', 200000, 0, 2, 'active')
    ON CONFLICT (user_id, id) DO UPDATE SET
      name = EXCLUDED.name, method = EXCLUDED.method, amount_minor = EXCLUDED.amount_minor,
      basis_points = EXCLUDED.basis_points, priority = EXCLUDED.priority, updated_at = now;
END $$;

-- ==================================----------------------
-- 2. Seed User 2: Bob ( Nigeria, NIN)
-- ==================================----------------------

DO $$
DECLARE
  v_user_id TEXT := 'user_bob';
  v_email TEXT := 'bob@paysplit.test';
BEGIN
  INSERT INTO users (id, first_name, last_name, email, password_hash, role, email_verified_at)
    VALUES (v_user_id, 'Bob', 'Marley', v_email,
      '$argon2id$v=19$m=19*t=2*p=1$ salt $hash', 'user', now())
    ON CONFLICT (email) DO NOTHING;

  INSERT INTO kyc_states (user_id, status, failure_reason, attempts, provider_reference)
    VALUES (v_user_id, 'not_started', '', 0, '')
    ON CONFLICT (user_id) DO UPDATE SET
      status = EXCLUDED.status, failure_reason = EXCLUDED.failure_reason,
      attempts = EXCLUDED.attempts, provider_reference = EXCLUDED.provider_reference;

  INSERT INTO beneficiaries (id, user_id, name, category, bank_code, bank_name, account_number_enc, account_number_masked, account_name, narration, status)
    VALUES ('ben_bob_001', v_user_id, 'Mother', 'Family', '002',
      ENC('0123456789'), '*****6789', 'MOTHER OKAFOR', 'Upkeep', 'active')
    ON CONFLICT (user_id, id) DO UPDATE SET
      account_number_enc = EXCLUDED.account_number_enc,
      account_number_masked = EXCLUDED.account_number_masked,
      account_name = EXCLUDED.account_name,
      narration = EXCLUDED.narration, updated_at = now();

  -- Split rule: fixed 50,000 kobo to beneficiary
  INSERT INTO split_rules (id, user_id, name, destination_type, destination_id, method, amount_minor, basis_points, priority, status)
    VALUES ('sr_bob_001', v_user_id, 'Send to Mother', 'beneficiary', 'ben_bob_001', 'fixed', 50000, 0, 1, 'active')
    ON CONFLICT (user_id, id) DO UPDATE SET
      name = EXCLUDED.name, method = EXCLUDED.method, amount_minor = EXCLUDED.amount_minor,
      basis_points = EXCLUDED.basis_points, priority = EXCLUDED.priority, updated_at = now;
END $$;

-- ==================================----------------------
-- 3. Seed User 3: Carol (International, verified)
-- ==================================----------------------

DO $$
DECLARE
  v_user_id TEXT := 'user_carol';
  v_email TEXT := 'carol@paysplit.test';
BEGIN
  INSERT INTO users (id, first_name, last_name, email, password_hash, role, email_verified_at)
    VALUES (v_user_id, 'Carol', 'Danvers', v_email,
      '$argon2id$v=19$m=19*t=2*p=1$ salt $hash', 'user', now())
    ON CONFLICT (email) DO NOTHING;

  INSERT INTO kyc_states (user_id, status, failure_reason, attempts, provider_reference)
    VALUES (v_user_id, 'approved', '', 0, 'fake-ref-123')
    ON CONFLICT (user_id) DO UPDATE SET
      status = EXCLUDED.status, failure_reason = EXCLUDED.failure_reason,
      attempts = EXCLUDED.attempts, provider_reference = EXCLUDED.provider_reference;

  -- Salary account already active
  INSERT INTO salary_accounts (user_id, provider_reference, account_number, account_name, bank_name, status, expected_salary_day)
    VALUES (v_user_id, 'fake-salary-account', '0123456789', 'PAYSPLIT TEST USER', 'Test Bank', 'active', 15);

  -- Create a wallet
  INSERT INTO wallets (id, user_id, name, category, target, description, status)
    VALUES ('wallet_carol_001', v_user_id, 'Travel Fund', 'Savings', 1000000, 'Save for dream vacation', 'active')
    ON CONFLICT (user_id, id) DO UPDATE SET
      name = EXCLUDED.name, category = EXCLUDED.category, target = EXCLUDED.target,
      description = EXCLUDED.description, updated_at = now();

  -- Split rule: percentage 20% to wallet
  INSERT INTO split_rules (id, user_id, name, destination_type, destination_id, method, amount_minor, basis_points, priority, status)
    VALUES ('sr_carol_001', v_user_id, 'Travel allocation', 'wallet', 'wallet_carol_001', 'percentage', 0, 2000, 1, 'active')
    ON CONFLICT (user_id, id) DO UPDATE SET
      name = EXCLUDED.name, method = EXCLUDED.method, basis_points = EXCLUDED.basis_points,
      priority = EXCLUDED.priority, updated_at = now;
END $$;

-- ==================================----------------------
-- 4. Seed salary payments
-- ==================================----------------------

-- Ada's salary payment (600,000 kobo = 6,000 NGN)
INSERT INTO salary_payments (id, user_id, provider, provider_reference, pay_cycle, amount_minor, allocated_minor, remaining_minor, occurred_at)
  VALUES ('sp_ada_001', 'user_ada', 'paystack', 'sp_ada_001', '2026-01', 600000, 0, 600000, now() - interval '1 day')
ON CONFLICT (provider_reference) DO NOTHING;

-- Bob's salary payment
INSERT INTO salary_payments (id, user_id, provider, provider_reference, pay_cycle, amount_minor, allocated_minor, remaining_minor, occurred_at)
  VALUES ('sp_bob_001', 'user_bob', 'paystack', 'sp_bob_001', '2026-01', 450000, 0, 450000, now() - interval '2 day')
ON CONFLICT (provider_reference) DO NOTHING;

-- Carol's salary payment
INSERT INTO salary_payments (id, user_id, provider, provider_reference, pay_cycle, amount_minor, allocated_minor, remaining_minor, occurred_at)
  VALUES ('sp_carol_001', 'user_carol', 'paystack', 'sp_carol_001', '2026-01', 750000, 0, 750000, now() - interval '3 day')
ON CONFLICT (provider_reference) DO NOTHING;

-- =======================================================
-- Helper: ENC encrypts a plain text account number
-- =======================================================
CREATE OR REPLACE FUNCTION ENC(text) RETURNS bytea AS $$
DECLARE
  key_b64 TEXT := current_setting('app.encryption_key', true, false);
  key_bytes BYTEA;
BEGIN
  IF key_b64 IS NULL THEN
    key_b64 := 'ZGV2LW9ubHktZW5jcnlwdGlvbi1rZXktMzItYnl0ZSE=';
  END IF;
  key_bytes := decode(key_b64, 'base64');
  RETURN encode(pgp_sym_encrypt($1, key_bytes), 'base64');
END;
$$ LANGUAGE plpgsql SECURITY DEFINER;

-- =======================================================
-- 5. Set app configuration for encryption key
-- =======================================================
-- Set the encryption key via: set app.encryption_key = 'ZGV2LW9ubHktZW5jcnlwdGlvbi1rZXktMzItYnl0ZSE=';
-- This function uses pgp_sym_encrypt to mimic the Go cipher box behavior.

-- Default admin user (if not already seeded)
INSERT INTO users (id, first_name, last_name, email, password_hash, role, email_verified_at)
  VALUES ('admin_001', 'PaySplit', 'Admin', 'admin@paysplit.test',
    '$argon2id$v=19$m=19*t=2*p=1$ salt $hash', 'admin', now())
ON CONFLICT (email) DO NOTHING;