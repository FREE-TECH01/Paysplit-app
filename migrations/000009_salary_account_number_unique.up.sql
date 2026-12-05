-- Salary Account attribution (issue 06 review).
--
-- An incoming provider credit is attributed to a User by account number, so two
-- Salary Accounts sharing a number would make a credit land on an arbitrary one
-- of them. The number is unique across Users once issued; accounts still being
-- provisioned hold an empty placeholder and are excluded.

CREATE UNIQUE INDEX salary_accounts_account_number_unique
 ON salary_accounts (account_number)
 WHERE account_number <> '';