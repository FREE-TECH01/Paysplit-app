-- Beneficiaries: cache the payment provider's transfer recipient code (issue 06).

ALTER TABLE beneficiaries
  DROP COLUMN recipient_code;
