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

-- A Journal Entry whose debits and credits differ is rejected at commit. The
-- check is deferred so the postings can be inserted after their entry.
CREATE FUNCTION ledger_require_balanced() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
 net BIGINT;
BEGIN
 SELECT COALESCE(SUM(CASE WHEN direction = 'debit' THEN amount_minor ELSE -amount_minor END), 0)
 INTO net
 FROM ledger_postings
 WHERE entry_id = NEW.id;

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
