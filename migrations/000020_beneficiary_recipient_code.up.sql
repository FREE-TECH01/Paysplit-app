-- Beneficiaries: cache the payment provider's transfer recipient code (issue 06).
--
-- A Paystack transfer recipient is keyed on the account and bank. Storing the
-- recipient code on the Beneficiary row lets later transfers reuse it instead of
-- creating a second provider recipient record for the same Beneficiary. The
-- column is nullable: beneficiaries created before this migration are backfilled
-- on their first transfer rather than failing outright.

ALTER TABLE beneficiaries
  ADD COLUMN recipient_code TEXT;
