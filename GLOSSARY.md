# PaySplit

PaySplit routes confirmed salary payments from a user's dedicated Salary Account into Wallets and Beneficiaries according to the user's Split Rules.

## Language

**User**:
A person who owns a PaySplit account and the financial resources attached to it.
_Avoid_: customer, client, account

**Admin**:
An authorized PaySplit operator who can inspect Users and initiate test salary pay-ins.
_Avoid_: operator, staff, back-office user

**Salary Account**:
The dedicated virtual collection account provisioned for a **User** to receive salary.
_Avoid_: collection account, virtual account, funding account

**Salary Payment**:
A confirmed incoming credit to a **Salary Account** that is available to fund a **Split Execution**.
_Avoid_: deposit, income, credit

**Salary Pay-in**:
An **Admin**-initiated test credit to a **Salary Account** that becomes a **Salary Payment** once confirmed.
_Avoid_: deposit, top-up, funding

**Pay Cycle**:
The calendar month a **Salary Payment** is attributed to for display and reporting. It does not trigger a **Split Execution**.
_Avoid_: billing cycle, pay period, run

**Wallet**:
An internal PaySplit destination that holds allocated funds for a purpose.
_Avoid_: savings account, pot, sub-account

**Beneficiary**:
An external recipient with payout details that can receive an **Allocation**.
_Avoid_: payee, recipient, contact

**Destination**:
A **Wallet** or **Beneficiary** that a **Split Rule** can target.
_Avoid_: target, endpoint

**Split Rule**:
A **User**'s instruction to allocate a fixed amount or percentage of a **Salary Payment** to one **Destination**, with a priority and status.
_Avoid_: allocation rule, split config

**Split Rule Status**:
The lifecycle state of a **Split Rule**: draft, active, paused, or deleted.
_Avoid_: rule state, enabled

**Split Execution**:
One processing run of active **Split Rules** against exactly one **Salary Payment**.
_Avoid_: split, run, payout batch

**Split Execution Status**:
The outcome of a **Split Execution**: pending, successful, partially completed, or failed.
_Avoid_: run result, split state

**Allocation**:
The amount a **Split Rule** requests or receives within a **Split Execution**.
_Avoid_: share, portion

**Transfer**:
A single external payment attempt from PaySplit to a **Beneficiary**.
_Avoid_: payout, disbursement

**Transfer Status**:
The normalized state of a **Transfer**: pending, processing, success, failed, or retrying.
_Avoid_: payment status, payout status

**Disbursement**:
The act of moving funds out of a **Salary Account** or **Wallet** as part of a **Split Execution**.
_Avoid_: payout, transfer (when meaning the general act)

**Wallet Return**:
An internal movement of funds from a **Wallet** back to the **Salary Account**.
_Avoid_: withdrawal, cash-out, transfer

**Remaining Salary**:
Funds in a **Salary Account** that a **Split Execution** did not allocate.
_Avoid_: leftover, balance

**KYC**:
Identity verification plus liveness required before a **User** may perform a **Restricted Financial Action**.
_Avoid_: verification, onboarding

**Verification Status**:
The normalized state of a **User**'s **KYC**: not started, in progress, pending review, action required, approved, rejected, or re-verification required.
_Avoid_: KYC status

**KYC Tier**:
A level of financial eligibility granted by a **Verification Status**. v1 has `unverified` (configuration only) and `verified` (full financial access within limits).
_Avoid_: level, account tier

**Restricted Financial Action**:
An action that moves or commits money and therefore requires an approved **KYC** and eligibility.
_Avoid_: financial action

**Ledger**:
The double-entry record of every financial movement in PaySplit.
_Avoid_: transactions, book

**Ledger Account**:
A named account in the **Ledger** that receives debits and credits.
_Avoid_: balance, bucket

**Journal Entry**:
A balanced set of **Postings** in the **Ledger** for one financial event.
_Avoid_: transaction, entry

**Posting**:
A single debit or credit line in a **Journal Entry**.
_Avoid_: line item, movement

**Reconciliation**:
The process of comparing the **Ledger** against the payment provider's record of truth.
_Avoid_: sync, audit

**Run Now**:
A manual **Split Execution** initiated by a **User** against one **Salary Payment** with unallocated funds.
_Avoid_: manual split, trigger
