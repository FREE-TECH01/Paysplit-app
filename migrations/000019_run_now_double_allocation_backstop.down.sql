DROP TRIGGER IF EXISTS split_allocations_parent_payment ON split_allocations;
DROP FUNCTION IF EXISTS split_allocations_require_parent_payment();
DROP INDEX IF EXISTS split_allocations_one_funding_idx;
DROP FUNCTION IF EXISTS split_allocations_assert_single_funding();
ALTER TABLE split_allocations DROP COLUMN IF EXISTS salary_payment_id;