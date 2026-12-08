-- REMEDIATION SUPPORT — READ ONLY. This script changes nothing.
--
-- Migration 000019 creates split_allocations_one_funding_idx, a unique index
-- over (split_rule_id, salary_payment_id) restricted to funded Allocations. An
-- environment that already holds two funded Allocations for one pair fails the
-- migration, and the deploy is stuck until the duplicates are resolved.
--
-- Resolving a double funding is a human decision: both Allocations may have
-- moved real money, and which one to keep — or whether to reverse one — depends
-- on facts this script cannot see. So it lists, and nothing more.
--
-- Usage:
--   psql "$DATABASE_URL" -f scripts/duplicate-funded-allocations.sql
--
-- The Salary Payment is always taken from the parent Split Execution rather
-- than from split_allocations.salary_payment_id. That column is added by
-- migration 000019 itself, so it does not exist in the environment this script
-- is meant for — a failed 000019 rolls its own transaction back. The execution
-- is also where the value comes from, so the two agree by construction.
--
-- Funded means status IN ('success', 'pending', 'retrying'), the same set the
-- index covers: 'skipped' and 'failed' moved nothing.

\echo '=== Conflicting (Split Rule, Salary Payment) pairs ==='
\echo 'One row per pair holding more than one funded Allocation.'

SELECT
 pair.split_rule_id,
 pair.salary_payment_id,
 pair.funded_allocations,
 pair.allocation_ids
FROM (
 SELECT
  a.split_rule_id,
  se.salary_payment_id,
  count(*) AS funded_allocations,
  string_agg(a.id, ', ' ORDER BY a.id) AS allocation_ids
 FROM split_allocations a
 JOIN split_executions se ON se.id = a.split_execution_id
 WHERE a.status IN ('success', 'pending', 'retrying')
 GROUP BY a.split_rule_id, se.salary_payment_id
 HAVING count(*) > 1
) pair
ORDER BY pair.funded_allocations DESC, pair.split_rule_id, pair.salary_payment_id;

\echo ''
\echo '=== The Allocations behind those pairs ==='
\echo 'Inspect these before deciding which funding to keep. Nothing here is'
\echo 'deleted by this script.'

SELECT
 a.id AS allocation_id,
 a.split_rule_id,
 r.name AS rule_name,
 r.status AS rule_status,
 se.salary_payment_id,
 sp.amount_minor AS payment_amount_minor,
 sp.occurred_at AS payment_occurred_at,
 a.split_execution_id,
 se.trigger_kind,
 a.status AS allocation_status,
 a.allocated_amount_minor,
 a.destination_type,
 a.destination_id,
 a.created_at
FROM split_allocations a
JOIN split_executions se ON se.id = a.split_execution_id
LEFT JOIN split_rules r ON r.id = a.split_rule_id
LEFT JOIN salary_payments sp ON sp.id = se.salary_payment_id
WHERE a.status IN ('success', 'pending', 'retrying')
 AND (a.split_rule_id, se.salary_payment_id) IN (
  SELECT a2.split_rule_id, se2.salary_payment_id
  FROM split_allocations a2
  JOIN split_executions se2 ON se2.id = a2.split_execution_id
  WHERE a2.status IN ('success', 'pending', 'retrying')
  GROUP BY a2.split_rule_id, se2.salary_payment_id
  HAVING count(*) > 1
 )
ORDER BY se.salary_payment_id, a.split_rule_id, a.created_at, a.id;