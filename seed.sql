-- seed.sql: demo accounts for local development and demos.
--
-- Run AFTER the migrations have been applied (the server applies them on
-- startup when DB_MIGRATE_ON_START is true). Then:
--
--   psql "$DATABASE_URL" -f seed.sql
--
-- These are DEMO credentials for a local database running fake providers.
-- They are not secrets and must never be used against a real environment.
--
--   ada@paysplit.test   DemoPass12345
--   bob@paysplit.test   DemoPass12345
--   carol@paysplit.test DemoPass12345
--
-- The password_hash values below are real Argon2id digests produced by
-- auth.HashPassword (golang.org/x/crypto/argon2, m=19456 t=2 p=1, 32-byte
-- key, 16-byte salt, base64 raw-std without padding) and round-tripped
-- through auth.VerifyPassword, so these accounts really do log in via
-- POST /api/v1/auth/login. Do not replace them with a placeholder: the
-- previous revision stored the literal string
-- "$argon2id$v=19$m=19*t=2*p=1$ salt $hash", which no verifier accepts.
--
-- The script is idempotent and converges on the email address, which is the
-- column the application actually keys a login on: re-running it refreshes the
-- same accounts, and an address that already exists (for example one an older
-- revision of demo.sh registered) is adopted rather than rejected. The whole
-- script runs in one transaction, so a failure leaves the database untouched.
--
-- WHAT IS DELIBERATELY *NOT* SEEDED, AND WHY
-- ------------------------------------------
-- Beneficiaries, Split Rules, Salary Accounts, and Salary Payments are left
-- to the application on purpose:
--
--   * beneficiaries.account_number_enc is AES-256-GCM ciphertext sealed by
--     internal/cipher under ENCRYPTION_KEY. Portable SQL cannot produce that
--     format (Postgres has no AES-GCM), so any value baked into this file
--     would only decrypt under one specific key and would break every read of
--     the Beneficiary list under any other key. POST /api/v1/beneficiaries
--     seals it correctly and resolves the account name through the provider.
--   * A Salary Account is provisioned by the payment provider as a side
--     effect of KYC approval. Inserting a salary_accounts row by hand would
--     claim an account number the provider never issued.
--   * A Salary Payment and its Ledger Postings must be written together: the
--     Ledger is the only source of truth for money and is append-only, so a
--     payment row without its balanced journal entry would leave a derived
--     balance that can never be corrected. Credit money through
--     POST /api/v1/admin/pay-ins and its simulate-credit fallback instead.
--
-- demo.sh creates the Beneficiary, Split Rule, and Salary Pay-in through the
-- API for exactly this reason.

BEGIN;

-- ==================================
-- 1. Demo users
-- ==================================
-- email_verified_at is set so a seeded account is usable straight after
-- logging in. The id is only a suggestion: on conflict the existing row keeps
-- its id and takes the demo credentials, so an address registered earlier is
-- adopted instead of blocking the seed.

INSERT INTO users (id, first_name, last_name, email, password_hash, role, email_verified_at)
VALUES (
  'usr_demo_ada', 'Ada', 'Lovelace', 'ada@paysplit.test',
  '$argon2id$v=19$m=19456,t=2,p=1$UDXITwxxUUIpFNEfvYrEnA$cosR8gnvOfNTqB1szqXigA2YbkaxIdYcsK1pgpF6BV8',
  'user', now()
)
ON CONFLICT (email) DO UPDATE SET
  first_name      = EXCLUDED.first_name,
  last_name       = EXCLUDED.last_name,
  password_hash   = EXCLUDED.password_hash,
  role            = EXCLUDED.role,
  email_verified_at = COALESCE(users.email_verified_at, now()),
  updated_at      = now();

INSERT INTO users (id, first_name, last_name, email, password_hash, role, email_verified_at)
VALUES (
  'usr_demo_bob', 'Bob', 'Marley', 'bob@paysplit.test',
  '$argon2id$v=19$m=19456,t=2,p=1$UDXITwxxUUIpFNEfvYrEnA$cosR8gnvOfNTqB1szqXigA2YbkaxIdYcsK1pgpF6BV8',
  'user', now()
)
ON CONFLICT (email) DO UPDATE SET
  first_name      = EXCLUDED.first_name,
  last_name       = EXCLUDED.last_name,
  password_hash   = EXCLUDED.password_hash,
  role            = EXCLUDED.role,
  email_verified_at = COALESCE(users.email_verified_at, now()),
  updated_at      = now();

INSERT INTO users (id, first_name, last_name, email, password_hash, role, email_verified_at)
VALUES (
  'usr_demo_carol', 'Carol', 'Danvers', 'carol@paysplit.test',
  '$argon2id$v=19$m=19456,t=2,p=1$UDXITwxxUUIpFNEfvYrEnA$cosR8gnvOfNTqB1szqXigA2YbkaxIdYcsK1pgpF6BV8',
  'user', now()
)
ON CONFLICT (email) DO UPDATE SET
  first_name      = EXCLUDED.first_name,
  last_name       = EXCLUDED.last_name,
  password_hash   = EXCLUDED.password_hash,
  role            = EXCLUDED.role,
  email_verified_at = COALESCE(users.email_verified_at, now()),
  updated_at      = now();

-- ==================================
-- 2. KYC state
-- ==================================
-- not_started is the honest starting point: each account still has to pass
-- POST /api/v1/kyc/start, which is what provisions its Salary Account. The
-- user id is read back from the table rather than assumed, so it stays correct
-- when an existing row was adopted above.

INSERT INTO kyc_states (user_id, status, failure_reason, attempts, provider_reference)
SELECT id, 'not_started', '', 0, NULL
FROM users
WHERE email IN ('ada@paysplit.test', 'bob@paysplit.test', 'carol@paysplit.test')
ON CONFLICT (user_id) DO UPDATE SET
  status             = EXCLUDED.status,
  failure_reason     = EXCLUDED.failure_reason,
  attempts           = EXCLUDED.attempts,
  provider_reference = EXCLUDED.provider_reference,
  updated_at         = now();

-- ==================================
-- 3. Report what landed
-- ==================================
-- Prints the seeded accounts so the run is self-evidencing. Changes nothing.

SELECT id, email, role, email_verified_at IS NOT NULL AS email_verified
FROM users
WHERE email IN ('ada@paysplit.test', 'bob@paysplit.test', 'carol@paysplit.test')
ORDER BY email;

COMMIT;