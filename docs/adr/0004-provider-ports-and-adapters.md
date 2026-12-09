# Third-party providers sit behind ports and adapters

Dojah (KYC) and Paystack (payments) are the v1 adapters, but the split engine, ledger, and scheduler never import a provider SDK. Each provider is hidden behind a small port (`VerificationProvider`, `PaymentProvider`) with normalized statuses, and a region router selects the adapter from the user's country. This is more code than calling the SDKs directly, but it keeps the core testable and makes an international KYC adapter or a different payment rail a substitution rather than a rewrite.
