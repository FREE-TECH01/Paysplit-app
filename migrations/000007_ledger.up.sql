-- Ledger: Journal Entries and Postings (issue 06).
--
-- The Ledger is the only source of truth for money. Balances are derived by
-- summing Postings; there is no mutable balance column (ADR 0006). Postings are
-- insert-only and every Journal Entry must balance at commit.

CREATE TABLE journal_entries (
 id TEXT PRIMARY KEY,
 reference TEXT NOT NULL UNIQUE,
 description TEXT NOT NULL DEFAULT '',
 created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE ledger_postings (
 id TEXT PRIMARY KEY,
 entry_id TEXT NOT NULL REFERENCES journal_entries (id) ON DELETE CASCADE,
 account TEXT NOT NULL,
 direction TEXT NOT NULL CHECK (direction IN ('debit', 'credit')),
 amount_minor BIGINT NOT NULL CHECK (amount_minor > 0),
 created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX ledger_postings_entry_id_idx ON ledger_postings (entry_id);
CREATE INDEX ledger_postings_account_idx ON ledger_postings (account);

-- A Journal Entry that is empty, or whose debits and credits differ, is
-- rejected at commit. The check is deferred so the postings can be inserted
-- after their entry.
CREATE FUNCTION ledger_require_balanced() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
 net BIGINT;
 postings BIGINT;
BEGIN
 SELECT COUNT(*), COALESCE(SUM(CASE WHEN direction = 'debit' THEN amount_minor ELSE -amount_minor END), 0)
 INTO postings, net
 FROM ledger_postings
 WHERE entry_id = NEW.id;

 IF postings = 0 THEN
  RAISE EXCEPTION 'ledger: journal entry % has no postings', NEW.id
   USING ERRCODE = 'check_violation';
 END IF;

 IF net <> 0 THEN
  RAISE EXCEPTION 'ledger: journal entry % is unbalanced by % minor', NEW.id, net
   USING ERRCODE = 'check_violation';
 END IF;

 RETURN NEW;
END;
$$;

CREATE CONSTRAINT TRIGGER ledger_entries_balanced
 AFTER INSERT ON journal_entries
 INITIALLY DEFERRED FOR EACH ROW
 EXECUTE FUNCTION ledger_require_balanced();

-- A Posting added after its entry committed would leave a permanently
-- unbalanced entry that was never checked, so the parent entry is re-verified
-- whenever a Posting is inserted. Deferred for the same reason: an entry is
-- balanced only once all of its Postings are in.
CREATE FUNCTION ledger_require_parent_balanced() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
 net BIGINT;
BEGIN
 SELECT COALESCE(SUM(CASE WHEN direction = 'debit' THEN amount_minor ELSE -amount_minor END), 0)
 INTO net
 FROM ledger_postings
 WHERE entry_id = NEW.entry_id;

 IF net <> 0 THEN
  RAISE EXCEPTION 'ledger: journal entry % is unbalanced by % minor', NEW.entry_id, net
   USING ERRCODE = 'check_violation';
 END IF;

 RETURN NEW;
END;
$$;

CREATE CONSTRAINT TRIGGER ledger_postings_balanced
 AFTER INSERT ON ledger_postings
 INITIALLY DEFERRED FOR EACH ROW
 EXECUTE FUNCTION ledger_require_parent_balanced();

-- The Ledger is append-only (ADR 0006): a correction is a new reversing entry,
-- never an edit or a removal. Both tables reject UPDATE and DELETE so the
-- derived balance cannot be rewritten behind the Ledger's back.
CREATE FUNCTION ledger_reject_mutation() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
 RAISE EXCEPTION 'ledger: % is append-only', TG_TABLE_NAME
  USING ERRCODE = 'read_only_sql_transaction';
END;
$$;

CREATE TRIGGER ledger_postings_append_only
 BEFORE UPDATE OR DELETE ON ledger_postings
 FOR EACH ROW EXECUTE FUNCTION ledger_reject_mutation();

CREATE TRIGGER ledger_entries_append_only
 BEFORE UPDATE OR DELETE ON journal_entries
 FOR EACH ROW EXECUTE FUNCTION ledger_reject_mutation();
