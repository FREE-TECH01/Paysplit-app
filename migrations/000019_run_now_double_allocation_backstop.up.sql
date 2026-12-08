-- Run Now double-allocation backstop (issue 25, spec §8).
--
-- Two safeguards already keep simultaneous Run Now calls from paying twice:
-- the Split Engine excludes Split Rules that already have an Allocation for
-- the Salary Payment, and it serialises work on that payment with an advisory
-- lock (issue 13). This migration puts the same invariant in the database, so
-- a duplicate Allocation is impossible even when both of those fail.
--
-- The guarded pair is (Split Rule, Salary Payment). An Allocation reaches the
-- pair only through its Split Execution, so the payment is denormalised onto
-- the Allocation row here and derived from the execution rather than supplied
-- by callers: the guarded key can then be neither missing nor pointing at a
-- payment the Allocation was not run against.

ALTER TABLE split_allocations ADD COLUMN salary_payment_id TEXT;

UPDATE split_allocations sa
 SET salary_payment_id = se.salary_payment_id
 FROM split_executions se
 WHERE se.id = sa.split_execution_id;

ALTER TABLE split_allocations
 ALTER COLUMN salary_payment_id SET NOT NULL;

-- The payment identity is always the parent execution's. Deriving it here
-- keeps the guarded key a pure function of split_execution_id, which is
-- already a foreign key, so the column needs no foreign key of its own and no
-- caller can widen the backstop by passing a payment of its choosing.
CREATE FUNCTION split_allocations_require_parent_payment() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
 parent_payment_id TEXT;
BEGIN
 SELECT salary_payment_id INTO parent_payment_id
 FROM split_executions
 WHERE id = NEW.split_execution_id;

 IF parent_payment_id IS NULL THEN
  RAISE EXCEPTION 'splitexecutions: split execution % does not exist', NEW.split_execution_id
   USING ERRCODE = 'foreign_key_violation';
 END IF;

 NEW.salary_payment_id := parent_payment_id;
 RETURN NEW;
END;
$$;

-- Re-derived on UPDATE too, so a later status change cannot move an Allocation
-- onto another payment and slip past the index below.
CREATE TRIGGER split_allocations_parent_payment
 BEFORE INSERT OR UPDATE ON split_allocations
 FOR EACH ROW EXECUTE FUNCTION split_allocations_require_parent_payment();

-- The pre-flight check, as a function so that an operator can re-run it by
-- hand after remediating, and so the check itself is covered by a test.
--
-- The index below cannot be built inside golang-migrate's transaction with
-- CONCURRENTLY, so an environment already holding two funded Allocations for
-- one pair fails here with a bare unique violation that names neither the
-- pairs nor what to do. This runs first and says both.
CREATE FUNCTION split_allocations_assert_single_funding() RETURNS void
LANGUAGE plpgsql AS $$
DECLARE
 pair_count BIGINT;
 offending TEXT;
BEGIN
 SELECT count(*), string_agg(detail, E'\n  ' ORDER BY detail)
  INTO pair_count, offending
 FROM (
  SELECT format(
   'split_rule_id=%s salary_payment_id=%s holds %s funded Allocation(s): %s',
   a.split_rule_id, a.salary_payment_id, count(*),
   (SELECT string_agg(x.id, ', ' ORDER BY x.id)
    FROM split_allocations x
    WHERE x.split_rule_id = a.split_rule_id
      AND x.salary_payment_id = a.salary_payment_id
      AND x.status IN ('success', 'pending', 'retrying'))) AS detail
  FROM split_allocations a
  WHERE a.status IN ('success', 'pending', 'retrying')
  GROUP BY a.split_rule_id, a.salary_payment_id
  HAVING count(*) > 1
 ) duplicated;

 IF pair_count > 0 THEN
  -- The way out is in the MESSAGE, not the HINT: the driver that reports a
  -- failed migration to the deploy log does not reliably carry a hint through.
  RAISE EXCEPTION
   'migration 000019 cannot claim the one-funding backstop: % (Split Rule, Salary Payment) pair(s) hold more than one funded Allocation. Resolving a double funding is a human decision, because the money moved. List them with scripts/duplicate-funded-allocations.sql, resolve each pair by hand, then re-run the migration and re-check with SELECT split_allocations_assert_single_funding();
  %',
   pair_count, offending
   USING ERRCODE = 'check_violation';
 END IF;
END;
$$;

-- Refuse the deploy before the index is attempted, so the failure names what
-- to fix instead of failing obscurely on a unique violation.
SELECT split_allocations_assert_single_funding();

-- At most one funded Allocation per (Split Rule, Salary Payment) pair: the
-- database backstop behind Run Now excluding rules already satisfied for that
-- payment (spec §8, stories 64 and 67).
--
-- Nothing here is soft-deleted. Wallets, Split Rules and Beneficiaries carry a
-- 'deleted' status, but Split Executions and Allocations do not, so every
-- execution counts towards the guard. Allocations of a since-deleted Split
-- Rule are included too: the money moved, and Run Now only ever evaluates
-- active rules.
--
-- 'success' has moved money and 'pending' is a Transfer whose money is
-- committed but unsettled, so both are funding. 'retrying' is a Transfer
-- campaign that posted again and is still owed a settlement, so it is funding
-- too. 'skipped' and 'failed' moved nothing and deliberately stay outside the
-- index, which is what lets Run Now retry them once funds are available
-- (story 65).
--
-- An environment that already holds two funded Allocations for one pair never
-- reaches this line: the check above refuses the migration first, naming the
-- pairs. The duplicates have to be resolved before the guarantee can be
-- claimed either way.
CREATE UNIQUE INDEX split_allocations_one_funding_idx
 ON split_allocations (split_rule_id, salary_payment_id)
 WHERE status IN ('success', 'pending', 'retrying');