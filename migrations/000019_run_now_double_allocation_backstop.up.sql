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
-- An environment that already holds two funded Allocations for one pair will
-- fail here, which is the point: the duplicates have to be resolved before the
-- guarantee can be claimed.
CREATE UNIQUE INDEX split_allocations_one_funding_idx
 ON split_allocations (split_rule_id, salary_payment_id)
 WHERE status IN ('success', 'pending', 'retrying');