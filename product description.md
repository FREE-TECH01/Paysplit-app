Backend Engineer
Build the PaySplit API and core engine
Timebox: 3 days


Read alongside the PaySplit Project Scope. Version 0.1 (Draft).

1. Project description
PaySplit is a fintech app that automatically routes a user's incoming salary into multiple destinations — savings and transfers to other people — based on rules the user defines, executed automatically every pay cycle.
Example. A user earns 600,000 monthly and sets rules: 10% to one destination, 100,000 to their mother, 50,000 to their brother, and save 200,000. Each pay cycle PaySplit splits the income and sends each amount to the right place automatically, keeping a clear record of every movement.
Your mandate. Build the PaySplit backend — the API and the engine behind it — that powers the product and is consumed by separate web and mobile clients. You are not building the UI; you deliver a secure, documented, deployed API plus the core logic: verification, the split engine, the money record, scheduling, and payments.
Verification (KYC). Nigerian candidates integrate Nigerian KYC (NIN/BVN + a liveness check). Candidates elsewhere use a global identity-verification provider of their choice with a liveness check.
Payments. Use any payment sandbox you choose, in test mode. No real money moves.
Real integrations. Authentication, KYC and payments must be wired to real provider sandboxes you sign up for — not mocked.
Free tools only. Build and run everything without any paid subscription, using your own sandbox accounts.
Important. We give you goals, not step-by-step instructions. How you design, structure and secure the system is up to you, and is part of what we are looking at. Choose your own stack.

3. What is expected
Build a secure, documented PaySplit API and the engine behind it. At minimum it should do the following well:
API & engine
Authentication (sign up, sign in, sessions, password reset), with every protected endpoint properly authorized.
KYC integrated via your region's provider; disbursement is blocked until a user is verified; unverified users face tiered limits.
An income source: a dedicated collection account (a virtual/dedicated account via a payment sandbox) that receives salary; a pay-in to it (simulated in sandbox) triggers the split. Fund the split from this collection account — do not debit a user's external bank account.
Create, read, update and delete wallets, beneficiaries, and split rules (fixed amount and/or percentage).
Execute the split automatically on a pay cycle and on a manual trigger; send money to beneficiaries and move funds to savings via the payment sandbox.
Expose transaction history, balances, and receipts/statements.
Qualities that matter
Money is handled accurately — amounts always reconcile, nothing is lost or created, and rounding is handled sensibly.
The system keeps a reliable, auditable record of every movement and of each account's balance.
Transfers are safe to retry and must never pay a beneficiary twice; failures and provider delays/callbacks are handled correctly.
The automatic split runs reliably and never double-runs for the same pay cycle.
The API is secure: enforced authorization, careful handling of secrets and personal data, validated inputs, and audited sensitive actions.
Key events (completed split, failed transfer, verification result) raise notifications and transactional emails.
The API is clean and documented well enough that a separate frontend/mobile team could build against it without talking to you.
Deliverables
A code repository with a clear README (setup, how to run, and an overview of your approach).
A working deployment (a live API URL) on a free host.
The OpenAPI specification for your API, plus a way to exercise it (a Postman collection or curl examples).
A short demo (3–5 minutes) showing the key flows working end to end.
A tool-choice writeup: the tools, sandboxes, platforms, languages and frameworks you used, and why. This is required.
Timebox. You have three days. Prefer a smaller, correct, well-built API over a large, broken one.

PaySplit
A fintech salary-splitter
One project to assess engineers, designers, and product & delivery roles — built end to end on free sandboxes, with real auth, KYC, and payments.


Talent Nation (build.talentnation.ai)
Version 0.1 (Draft) · Project scope — per-role instructions to follow

Contents



1. About this document
This scopes PaySplit, a single assessment project Talent Nation uses to evaluate multiple roles with one shared product. It defines what PaySplit is, the rules candidates work under, what each role builds, and how we judge the result. Detailed, per-role instruction sheets will follow; this document is the shared foundation everyone works from.
Design intent: PaySplit is simple to describe but genuinely hard to build well. The difficulty is deliberately concentrated where senior judgment shows — money correctness, security, integrations, and automation — so a strong submission cannot be faked.
2. The product: PaySplit
PaySplit automatically routes a person's incoming salary into multiple destinations — savings, obligations, and transfers to other people — based on rules the user defines, executed automatically every pay cycle.
Example. A user earns 600,000 monthly. They set rules: pay 10% tithe, send 100,000 to their mother and 50,000 to their brother, and save 200,000. Each pay cycle, PaySplit splits the income and disburses to each destination automatically, keeping a precise record of every movement.
It is a personal-finance product with both a web app and a mobile app.
3. Identity verification (KYC)
Every user completes KYC. Verification gates money movement: a user may set up rules while unverified, but cannot disburse until KYC is complete. Tiered limits (verified vs unverified) are expected.
3.1 Two regional KYC paths
Verification is regional. Each candidate integrates the path for their own region using free sandboxes they sign up for (see Appendix A). Payments are not region-locked — candidates may use any payment sandbox of their choice.
Path
KYC — identity + liveness
Nigeria
NIN and/or BVN verification plus a liveness/selfie check, via a Nigerian provider sandbox (e.g., Dojah, Smile ID, Prembly).
International
A seamless global provider of the candidate's choice for identity plus a liveness check (any free sandbox, e.g., Stripe Identity, Persona, Didit, Sumsub).

One interface behind both. The app exposes a single verification model and status; a region router selects the right provider adapter. A candidate implements the adapter for their own region, keeping the split engine, ledger and scheduler provider-agnostic (see Appendix B).
4. Functional scope
The end-to-end product surface. Depth per role is set in the per-role sheets; this is the full picture.
Authentication. Sign up / sign in (email+password or OTP), sessions, password reset; MFA is a bonus.
KYC. Identity verification plus a liveness check via a real provider sandbox, gating disbursement.
Income source. Link a bank / simulate an incoming salary via a payments sandbox (pay-in).
Wallets & beneficiaries. Create a savings wallet and add beneficiaries (people or businesses) with payout details.
Split rules. Allocate by fixed amount and/or percentage, with order/priority; validate against income; handle remainders and rounding.
Automatic execution. Run the split automatically on a pay cycle (monthly) and on a manual 'run now'; disburse via sandbox transfers; move to savings.
Ledger & history. A double-entry ledger; per-transaction status (pending / success / failed / retrying); statements and reconciliation.
Dashboard. Balances, the next scheduled split, recent activity, and verification status at a glance.
History & search. Paginated, filterable transaction history with per-transaction detail and status.
Notifications & email. In-app and email alerts on executions, failures, and verification — see §6.
Settings & management. Profile, security settings, and managing beneficiaries, wallets and split rules.
5. The hard parts (what we are really testing)
A working UI is table stakes. These are where strong candidates are separated from the rest, and they must be handled correctly:
Area
What correct looks like
Allocation engine
Fixed + percentage rules compose correctly; deterministic order; remainder and rounding rules defined; rejects over-allocation; handles insufficient funds gracefully.
Money representation
Amounts stored as integer minor units (e.g., kobo/cents); no floating-point money; currency explicit.
Double-entry ledger
Every movement is balanced (debits = credits); balances are derived from the ledger, not mutated in place; immutable, auditable entries.
Scheduling
A reliable pay-cycle scheduler plus manual trigger; missed-run handling; no duplicate runs for the same cycle.
Idempotency & retries
Transfers are idempotent (safe to retry); provider webhooks reconcile async status; no double-disbursement under retry or concurrency.
Reconciliation
System state is reconciled against the provider's record of truth; mismatches are detected and surfaced.
Security
AuthN/AuthZ enforced; PII protected; secrets never in the client or repo; input validation; least privilege; sensitive actions audited.

6. Cross-cutting requirements (easy to forget, still graded)
These apply across the whole product and are part of a complete submission — not optional polish. The per-role sheets scope which apply to each role.
Notifications. In-app plus email on key events: verification approved/rejected, split executed (full or partial), transfer failed or retrying, insufficient funds, upcoming scheduled split, and new-login/security alerts. Push/SMS optional.
Transactional email. Welcome/verify, verification result, a receipt per disbursement, failed-transfer alerts, and a monthly split summary. Free email sandboxes: Resend, Brevo, SendGrid (free tier), Mailtrap (email testing), Mailgun, Postmark.
Receipts & statements. Downloadable transaction receipts and account statements (CSV / PDF).
Audit log. Who did what and when for sensitive actions — rule changes, disbursements, verification, and logins.
Observability. Structured logging, error tracking (e.g., Sentry free tier), and health checks.
All UI states. Default, empty, loading, error and success on every screen; graceful handling of provider and network failures.
Accessibility. WCAG 2.2 AA for both web and mobile.
Localization & currency. Correct currency formatting, integer minor units, and timezone-aware scheduling.
Rate limiting & abuse protection. On authentication and other sensitive endpoints.
Data & privacy. User data export; PII handled with basic privacy hygiene; no sensitive data in logs.
Tests & docs. Meaningful automated tests, a clear README/setup, and the API documented (OpenAPI).
7. Platforms & who builds what
PaySplit has a web app and a mobile app, sharing one backend API.
Role
Surface they build
Frontend Engineer
The PaySplit web UI, consuming the provided API (see §8).
Backend Engineer
The PaySplit API and core engine (auth, KYC, split engine, ledger, scheduler, transfers, webhooks).
Mobile Engineer
The PaySplit mobile app, consuming the provided API.
Full Stack Engineer
Both web frontend and backend, integrated end to end — the complete product.
UI/UX Designer
The full web and mobile experience: flows, wireframes, hi-fi designs, an interactive prototype, and a design system.

8. What we provide vs. what candidates provide
Talent Nation provides. A canonical API contract (an OpenAPI specification) and a hosted reference sandbox of the PaySplit API, so Frontend, Mobile, and QA candidates can build and test without waiting on a backend. A design brief and any required brand assets are provided to the UI/UX candidate.
Candidates provide. Backend and Full Stack candidates build their own API and create their own free sandbox accounts for every third party (payments, KYC, bank-linking) and their own hosting. No Talent Nation keys are issued; resourcefulness in setting up sandboxes is part of the test.
Note: the OpenAPI contract is the backbone of the project — it is what lets independent roles build compatible pieces. It should be treated as the single source of truth for the API.
9. Constraints & rules
Free tools only — no paid subscriptions required to build or run the project.
Candidates create their own free sandbox accounts; Talent Nation does not issue keys.
Integrations must be real sandbox integrations (auth, KYC, payments, bank-linking) — not mocked — and the core engine must be fully built.
No real money moves: all transfers run in provider sandbox/test mode.
Tool-choice writeup (required). Every candidate lists the tools, sandboxes, platforms, languages and frameworks they used and justifies each choice — the architecture and the reasoning are graded, not just the result.
Engineers are given goals, not step-by-step instructions: seniors are expected to apply clean code, security, and sound architecture without being told.
10. Timeboxes by role
Role
Timebox
Note
Frontend Engineer
2 days
Web UI against the provided API.
Backend Engineer
3 days
API + engine + real KYC and payment integrations.
Mobile Engineer
3 days
Assumption — please confirm.
Full Stack Engineer
1 week (5–7 days)
Full product, end to end.
UI/UX Designer
5 days
Web + mobile, fully prototyped.
Product Manager
3 days
PRD, metrics, prioritization, roadmap.
Project Manager
3 days
Delivery plan, schedule, risks, RACI.
QA Engineer & Tester
3 days
Test plan + automated/manual tests.

11. Role coverage at a glance
What each role delivers and what we primarily assess. Full per-role sheets come next.
Role
Deliverable
Primarily assessed on
Frontend
Web UI for onboarding/KYC, split-rule builder, dashboard, history — against the provided API.
Component architecture, state, forms/validation, accessibility, API integration, UX fidelity.
Backend
API + engine: auth, KYC, split engine, double-entry ledger, scheduler, transfers, webhooks.
Clean architecture, security, money correctness, idempotency, tests, API design.
Mobile
Mobile app consuming the provided API, with onboarding/KYC, rules, dashboard.
Mobile architecture, secure token storage, offline/error handling, API integration, UX.
Full Stack
The complete product: web + backend + all integrations, end to end.
Breadth, integration, system design, trade-offs, correctness and security throughout.
UI/UX Designer
Flows, wireframes, hi-fi designs, interactive prototype, and design system for web + mobile.
Research/IA, interaction design, accessibility, visual craft, prototype quality.
Product Manager
A PRD for PaySplit: problem, personas, scope, success metrics, prioritization, roadmap.
Problem framing, scoping, metrics, prioritization, trade-off reasoning.
Project Manager
A delivery plan to build PaySplit with a team: WBS, schedule, risks, RACI, milestones.
Planning, estimation, risk management, dependency and stakeholder handling.
QA Engineer & Tester
A test plan plus automated and manual tests and bug reports against the provided app/API.
Test design, edge-case coverage, automation, defect reporting, risk-based prioritization.

12. Submission requirements
Each candidate submits, as applicable to their role:
A code repository (engineers/full stack) with a clear README: setup, architecture overview, and how to run it.
A working deployment (a live URL) on a free host where feasible.
A short demo video (e.g., 3–5 minutes) walking through the solution.
The required tool-choice writeup: tools/sandboxes/platforms used and why.
Designers submit the prototype link and design files; PM/PjM/QA submit their documents (PRD, plan, test artifacts).
13. Evaluation dimensions
Submissions are scored on dimensions weighted per role (detailed rubrics accompany the per-role sheets). Across roles we look at:
Correctness — does it do the right thing, including the hard money logic and edge cases?
Craft & clean code / clean design — structure, readability, maintainability, consistency.
Security & robustness — handling of auth, PII, secrets, failures, retries, and abuse.
Integration quality — real sandboxes wired correctly, with reconciliation and error handling.
Judgement & communication — tool choices, trade-offs, documentation, and the writeup.
14. Open questions & next steps
Confirm the Mobile Engineer timebox (assumed 3 days).
Confirm required notification channels (in-app + email mandatory; push/SMS optional?).
Decide whether to include an AI Engineering variant of this project (not currently in scope).
Confirm whether Talent Nation will host the reference API/OpenAPI sandbox, or provide the spec only.
Next: detailed, per-role instruction sheets (one per role) with task lists, acceptance criteria, and scoring rubrics, built on this shared scope.
Appendix A — Verification & payment sandboxes (free)
Suggested free sandboxes by capability and region. Candidates are not required to use these specific providers — they choose and justify their own — but every option below has a free sandbox/test tier.
Capability
Nigeria options
International options
KYC — identity + liveness
Dojah, Smile ID, Prembly (NIN, BVN, liveness)
Stripe Identity (test mode), Persona, Didit, Onfido, Sumsub, Veriff
Pay-in & transfers
Paystack, Flutterwave, Mono / Okra (bank linking)
Stripe (test), PayPal, Wise Platform, Square, Adyen, Checkout.com
Hosting / database
Supabase, Neon, Render, Railway, Vercel, Netlify (free tiers)
Supabase, Neon, Render, Railway, Vercel, Netlify (free tiers)

Notes: free tiers and sandbox terms change, and some providers require signup or a sandbox agreement. Test mode means simulated verification and payments — no real money or real PII — which is exactly what this assessment requires.
Appendix B — Provider-agnostic architecture
Because providers differ by region and by candidate choice, the product should isolate every third party behind a small interface, and keep the core logic independent of any vendor. This abstraction is itself graded.
A verification port, e.g. VerificationProvider with startKyc(), getStatus() and handleWebhook() — with a Nigeria adapter or an international adapter behind it.
A payments port, e.g. PaymentProvider with payIn(), transfer() and handleWebhook() — with an adapter for the candidate's chosen rail.
A region router that selects the right adapter from the user's country or account type.
A normalized model, so every provider's response maps to one internal verification/transfer record and one status set (pending / in_review / approved / rejected; pending / success / failed / retrying).
Vendor-independent core: the split engine, double-entry ledger and scheduler never import a specific provider SDK.

PaySplit — Product Requirements Document (PRD)
Version: 1.2
Product: PaySplit
1. Executive Summary
PaySplit helps salaried users automatically distribute confirmed salary payments into purpose-based Wallets and external Beneficiaries using rules they configure. Each eligible user receives a dedicated salary collection account. When salary is confirmed and available, PaySplit executes the user’s active split rules in priority order, then leaves any unallocated remainder in the salary account. Users can track Wallet balances and optional savings targets, manage Beneficiaries and split rules, and review transaction history and receipts. PaySplit will launch in Nigeria, with required identity verification and financial controls enforced before restricted transactions are permitted.
2. Problem Statement
People often receive their salary into a single account and then manually distribute it across savings, bills, rent, family support and other commitments. This repeated effort can make saving inconsistent, cause users to miss obligations, and leave them with limited visibility into how much of their salary has been allocated or remains available. Users also need a reliable way to understand whether their instructions were executed, what happened when funds were insufficient, and whether a transfer is pending, failed or complete. PaySplit addresses these problems by letting users configure salary allocation rules in advance and providing clear records of the resulting financial movements.
3. Product Opportunity
PaySplit combines salary allocation, destination management and payment automation in one product.
Each eligible user receives a dedicated virtual collection account intended to receive salary. When a salary payment is confirmed and available, PaySplit evaluates the user’s active split rules and distributes funds according to their configured priorities.
Users can create internal Wallets for financial goals and save external Beneficiaries for payments. A Wallet may optionally have a target amount, allowing the user to track progress toward that target. Each Wallet or Beneficiary can have no more than one split rule; users who want to allocate funds to multiple destinations create separate rules for those destinations.
Users can review salary received, allocations, Wallet balances, Beneficiary transfers and the amount remaining in their salary account. PaySplit must make the outcome of each salary split understandable and traceable.
4. Product Goals and Success Metrics
4.1 Product Goals
Make registration and required identity verification straightforward.
Provide each eligible user with a dedicated virtual salary collection account.
Allow users to organise salary allocations into purpose-based Wallets, with optional target amounts.
Allow users to save and manage external Beneficiaries.
Enable users to create understandable fixed-amount and percentage split rules.
Execute eligible salary splits automatically and support a manual Run Now action without allocating the same funds twice.
Allow users to reconfigure a destination’s existing split rule from its detail view.
Allow users to move eligible funds from a Wallet back to their salary account, subject to provider support.
Give users a clear overview of salary received, allocations, remaining salary and Wallet balances.
Maintain a reliable, searchable history of financial transactions.
Provide downloadable transaction receipts and account statements.
Prevent unauthorised transfers, duplicate execution, inaccurate balances and misleading transaction statuses.
Give authorized administrators visibility into users, salary transactions, destinations, split rules and split execution outcomes, and allow them to initiate test salary pay-ins.
4.2 Success Metrics

The following are proposed launch metrics. Numerical targets should be agreed after baseline data and operating constraints are understood.
Metric
What it measures
Signup completion rate
Percentage of users who successfully create an account
Email verification rate
Percentage of registered users who verify their email
KYC completion rate
Percentage of users who complete the required verification process
Virtual account provisioning rate
Percentage of eligible users successfully assigned a salary account
Wallet creation rate
Percentage of users who create at least one Wallet
Beneficiary setup rate
Percentage of users who successfully add a Beneficiary
Split-rule activation rate
Percentage of users who create and activate at least one rule
Successful split execution rate
Percentage of eligible split executions completed successfully
Duplicate execution rate
Number of duplicate split executions or transfers; target is zero
Transaction reconciliation rate
Percentage of financial transactions reconciled against authoritative records
Transfer failure rate
Percentage of attempted external transfers that fail
Receipt and statement availability
Percentage of eligible transactions for which receipts and statements are available
Active user retention
Percentage of users who continue using PaySplit over a defined period
Support contact rate
Frequency of support contacts related to onboarding, salary payments, rules and transfers


5. Target Users and Core Use Cases
5.1 Salaried Employees
A user receives a monthly salary into their dedicated PaySplit collection account and wants portions allocated to savings, bills, rent and family support.
5.2 Users with Multiple Financial Goals
A user wants to create separate Wallets for savings, emergencies, rent, education or other personal goals and automatically allocate salary to them. They may optionally set a target amount for a Wallet and track progress toward it.
5.3 Family Supporters
A user regularly sends money to parents, siblings or other people and wants to save their details as Beneficiaries and automate supported transfers.
5.4 Users Managing Monthly Commitments
A user wants to configure salary allocations in advance, track the next expected salary date and review the outcome of each monthly split.
6. Scope and Product Boundaries
6.1 Included in v1
Account registration and email verification.
Dashboard access after successful email verification.
Country and phone-number setup.
Nigeria identity verification using either BVN or NIN.
International identity-verification fields configured for supported jurisdictions.
Liveness verification where required.
Restricted access to financial actions until required verification is approved.
Dedicated virtual salary collection account for each eligible user.
Salary account details and account balance display.
Expected monthly salary date setup and management.
Wallet creation, categories, optional target amount, details and balance views.
Beneficiary creation, categories, details and management.
Split-rule creation using fixed amounts or percentages.
One split rule per Wallet or Beneficiary.
Split-rule priority, activation, editing, pausing and deletion.
Reconfiguration of a destination’s existing rule from its detail view.
Monthly automatic salary split.
Manual Run Now action.
Insufficient-funds and remainder handling.
Supported movement of money from a Wallet back to the salary account.
Dashboard and financial summaries.
Transaction history and transaction detail views.
Downloadable transaction receipts.
Downloadable CSV and PDF statements.
Settings, account management and notification preferences.
Admin authentication, password reset and profile settings.
Admin visibility into users, verification status, salary transactions, Wallets, Beneficiaries, split rules and execution outcomes.
Admin-initiated salary pay-ins to verified users’ salary accounts for testing.
Financial controls, reconciliation, error handling and auditability.
Transactional email notifications.
6.2 Excluded from v1
Linking existing personal bank accounts as an alternative salary funding method.
Receiving and automatically splitting other incoming payment types as a separate product use case.
Manual funding of Wallets from external bank accounts.
Direct external withdrawals from Wallets, unless separately approved.
Sender-specific and minimum-incoming-amount split conditions.
Weekly, fortnightly or arbitrary split schedules.
Automatic movement of the remaining salary into a Wallet or Beneficiary.
Investment, lending and credit products.
Unsupported payment rails or unapproved cross-border transfers.
Any financial capability not supported by the approved operating model and provider arrangements.
7. End-to-End User Journey
The main journey should feel connected from registration through everyday salary management.
Create an account: The user enters first name, last name, email address, password and confirm password.
Verify email: PaySplit sends an email verification link or code. The user must successfully verify their email before proceeding.
Access dashboard or continue onboarding: After email verification, the user can access the dashboard or continue with profile setup and identity verification. The dashboard should clearly prompt the user to complete remaining onboarding steps.
Set up profile: The user selects their country and enters their phone number.
Complete identity verification: If the selected country is Nigeria, the user chooses either BVN or NIN and completes the applicable verification process. Users in other supported countries follow the configured regional process.
Complete liveness: The user completes the liveness check where required.
Unlock financial functionality: Once mandatory verification and eligibility requirements are approved, the user can access the full financial functionality available in their market.
Obtain salary account: PaySplit provisions a dedicated virtual collection account through its banking or payment partner, subject to eligibility and provider requirements.
Set expected salary date: The user enters the expected day of the month their salary normally arrives.
Create destinations: The user creates Wallets and saves Beneficiaries. When creating a Wallet, the user may optionally enter a target amount. After entering destination details, the user can either save the destination or save it and proceed directly to create its split rule.
Create split rules: The user creates a separate fixed-amount or percentage rule for each destination and assigns each rule a priority. A destination can have only one rule.
Receive salary: The user's employer pays salary into their dedicated PaySplit collection account.
Execute split: Once the salary payment is confirmed and available, PaySplit automatically executes the active rules according to their priority.
Review and manage money: The user views allocations, Wallet balances and target progress where configured, Beneficiary transfers and salary remaining in the collection account. Where supported, the user can move money from a Wallet back to the salary account.
Review records: The user accesses transaction details, receipts and statements.
Manage preferences: The user manages their profile, security and notification preferences.
8. Functional Requirements, User Stories and Acceptance Criteria
This section is the single consolidated location for functional requirements, user stories and their acceptance criteria. Each requirement is grouped by product capability.
8.1 Registration, Email Verification and Onboarding
FR-01 — Register an account and verify email
Priority: Must have
User story: As a new user, I want to register and verify my email so that I can create a PaySplit account.
Acceptance criteria:
Registration form
The registration form contains:
First name — required.
Last name — required.
Email address — required.
Password — required.
Confirm password — required.
Email addresses must be validated. Password requirements must be displayed and enforced. Password and confirm password must match. Required fields must be validated before submission. Duplicate registration attempts must be handled safely.
After successful registration, PaySplit sends an email verification link or code.
Email verification
The user can verify their email using a valid, unexpired link or code. Invalid or expired verification attempts do not verify the email. The user can request another verification message, subject to rate limits. The user cannot proceed to profile setup until their email is verified.
FR-02 — Access the dashboard and continue onboarding
Priority: Must have
User story: As a user, I want to access my dashboard after verifying my email and continue onboarding when I am ready.
Acceptance criteria:
After successful email verification, the user can access the dashboard or continue directly to profile setup.
The dashboard indicates when profile setup or identity verification is incomplete.
The user can resume onboarding without restarting completed steps.
The user can access permitted dashboard and configuration features while verification is incomplete.
Restricted financial actions remain blocked until required verification and eligibility checks are approved.
The interface clearly explains which actions are unavailable and what the user must do to unlock them.
FR-03 — Set up profile and country
Priority: Must have
User story: As a user, I want to provide my country and phone number so that PaySplit can apply the correct onboarding and verification process.
Acceptance criteria:
The profile setup form contains Country and Phone number, both required.
Phone numbers are validated according to the selected country's format.
Country and phone number are saved against the user's profile.
FR-04 — Complete regional identity verification and liveness
Priority: Must have
User story: As a user, I want to complete the identity-verification process so that I can access PaySplit's financial functionality.
Acceptance criteria:
Nigeria identity verification
If the selected country is Nigeria, PaySplit displays two options: BVN and NIN. The user must select one option. Selecting BVN displays a required BVN field; selecting NIN displays a required NIN field. The user is not required to submit both identifiers for the initial verification step. The selected identifier is submitted to the approved verification provider.
Where the configured provider process requires a verification code, the user can enter and submit the code. Invalid or expired codes do not advance the process. Successful identity verification advances the user to liveness where required.
International identity verification
If the selected country is international, PaySplit displays the identity fields configured for that jurisdiction. Depending on the country and provider, fields may include legal name, date of birth, residential address, identity document details, document capture, verification code or additional challenge. Only applicable and supported fields are displayed. Required fields are clearly identified and validated. The user is informed if further information or manual review is required.
Liveness verification
Both Nigeria and international verification paths lead to the common liveness stage where required. The user receives clear instructions before starting. Required camera permissions are requested. The user can retry when permitted by the provider. Pending review is displayed as pending, not approved. Liveness is not marked successful until the required provider result is received. Overall KYC status becomes Approved only after all mandatory checks have passed.
Completion
Once mandatory onboarding and verification requirements are satisfied, the user receives access to the full financial functionality available to them. The user can return to an incomplete verification process without unnecessarily repeating completed steps. The system maintains the correct verification status and eligibility restrictions.
FR-05 — Display and maintain verification status
Priority: Must have
User story: As a user, I want to see my verification status so that I know whether I need to take further action.
Acceptance criteria:
The system supports statuses including Not started, In progress, Pending review, Action required, Approved, Rejected and Re-verification required where applicable.
Displayed status reflects the authoritative provider result.
The user receives a clear next step when action is required.
Provider-specific statuses are mapped consistently.
A status change updates the user's eligibility for applicable financial actions.
Sensitive identity information is masked and protected.
8.2 Financial Eligibility and Restrictions
FR-06 — Enforce verification and financial eligibility
Priority: Must have
User story: As PaySplit, I must ensure that users complete the required verification before performing restricted financial transactions.
Actions allowed after email verification but before KYC approval
Subject to applicable policy, users may log in and access the dashboard, view their profile and settings, view verification status and continue onboarding, view product explanations and onboarding guidance, create or edit Wallet configurations, add or edit Beneficiary details, and create or edit draft split rules.
These are configuration and viewing permissions; they do not authorise financial execution.
Restricted actions before KYC approval
Unless explicitly permitted by the provider and applicable policy, users must not be able to activate or execute financial split rules, receive funds through a virtual account where approved verification is required, initiate external Beneficiary transfers, move money from a Wallet to the salary account, or perform other restricted financial actions.
Acceptance criteria:
Every restricted action is checked by the backend.
A user cannot bypass restrictions by sending a direct API request.
The interface explains the restriction and the required next step.
Saved configurations do not execute while required eligibility is missing.
Once required verification and authorisation conditions are satisfied, permitted actions become available.
KYC approval alone does not bypass available-balance, transaction-limit or payment-authorisation controls.
8.3 Dedicated Salary Collection Account and Expected Salary Date
FR-07 — Provision a dedicated salary collection account
Priority: Must have
User story: As an eligible user, I want a dedicated virtual account so that my employer can pay my salary directly into PaySplit.
Acceptance criteria:
Each eligible user is assigned a dedicated virtual collection account through PaySplit's approved banking or payment partner.
The account is intended to receive the user's salary.
PaySplit initiates account provisioning after required eligibility and verification conditions are satisfied.
Users are not required to manually open an external bank account.
On successful provisioning, account name, account number and bank name are displayed.
Users can copy and share their salary account details with their employer or payroll department.
The account is associated with the correct PaySplit user and financial records.
Incoming salary payments are recorded against the correct user.
Funds are not treated as available for splitting until required provider and ledger confirmations are received.
Duplicate payment notifications do not create duplicate incoming transactions or split executions.
If account provisioning fails or remains pending, the user sees the correct status and next step.
Users can access their salary account details after setup.
FR-08 — Set and manage expected salary date
Priority: Must have
User story: As a user, I want to set the date I normally expect my salary so that PaySplit can show when my next salary and split are expected.
Acceptance criteria:
The user can set an expected salary date using a day of the month, from 1 to 31.
The date represents the user's expected monthly salary payment date.
The user can edit the expected date from the relevant account or salary settings.
The dashboard displays the next expected salary date.
The Split section displays the next expected split date based on the expected salary date.
If the selected day does not exist in a particular month, the expected date uses the last calendar day of that month.
The expected date is an estimate and must not be treated as confirmation that salary has been received.
PaySplit must not execute an automatic split solely because the expected date has arrived.
Automatic execution only begins after a qualifying salary payment has been confirmed and funds are available.
If salary has not arrived by the expected date, the interface must show that salary is still awaited rather than displaying a successful or completed split.
The user can update their expected salary date if their employer changes the payroll schedule.
8.4 Wallets and Beneficiaries
FR-09 — Create and manage Wallets
Priority: Must have
User story: As a user, I want to create Wallets with different purposes and optionally set a target amount so that I can organise and track my financial goals.
Acceptance criteria:
The Wallet creation form contains:
Wallet name — required.
Wallet category — required.
Target amount — optional.
Description — optional.
Supported categories include Savings, Emergency, Rent, Bills, Education, Travel, Investment and Other.
Users can select a category and enter a Wallet name. If the user enters a target amount, it must be a valid positive amount in the Wallet’s supported currency. A newly created Wallet starts with a zero balance. A successfully created Wallet appears in the user's Wallet list and is available as a split-rule destination.
After entering the Wallet details, the user can choose:
Save Wallet: create the Wallet and return to the Wallet experience. The user can create a split rule for it later.
Save Wallet and Create Split Rule: create the Wallet and proceed directly to the split-rule flow with that Wallet selected as the destination.
A Wallet can have no more than one split rule. If a rule already exists for the Wallet, the user is directed to reconfigure that rule rather than create another one. Users can edit supported Wallet details, including the target amount. A Wallet with a non-zero balance or pending transactions cannot be silently deleted. Wallets are linked to the correct user.
FR-10 — View Wallet details and activity
Priority: Must have
User story: As a user, I want to open a Wallet and understand its balance, purpose, target progress and activity.
Acceptance criteria:
The Wallet detail view displays:
Wallet name and category.
Target amount and progress, where a target is set.
Available balance.
Total amount allocated to the Wallet.
Total amount moved back to the salary account.
Pending or unavailable amounts, where applicable.
Linked split rule, if one exists.
Recent Wallet activity and access to full transaction history.
When a target is set, progress is calculated using the Wallet’s current balance against its target amount. The target is informational: it does not lock funds, prevent transfers or change split execution. The user can edit or remove the target. If no target is set, target progress is not displayed.
The user can access supported Wallet settings. Balances and activity agree with authoritative financial records.
FR-11 — Move money from a Wallet back to the salary account
Priority: Should have, subject to provider support
User story: As a user, I want to move money from my Wallet back to my salary account so that I can access funds I previously allocated.
Acceptance criteria:
The user can initiate a move from an eligible Wallet to their own dedicated salary account.
The action is labelled clearly, such as Move to Salary Account.
The user enters the amount to move.
The confirmation screen shows the source Wallet, destination salary account, amount and applicable fees.
The system validates the Wallet's available balance, pending transactions, user eligibility and provider permissions.
An amount exceeding the available Wallet balance is rejected.
The transaction is recorded as an internal movement from the Wallet to the salary account, not as an external Beneficiary transfer.
The Wallet balance and salary account balance are updated according to the authoritative transaction state.
Pending, failed and successful movements are displayed accurately.
Duplicate requests cannot move the same funds more than once.
If the provider does not support this movement, the capability must not be presented as available until an approved alternative is established.
FR-12 — Add and manage Beneficiaries
Priority: Must have
User story: As a user, I want to save Beneficiaries with their payment details and categories so that I can select them when creating split rules.
Acceptance criteria:
The Beneficiary creation form contains:
Beneficiary name — required.
Beneficiary category — required.
Bank name — required.
Account number — required.
Account name — populated through account lookup where supported.
Payment narration or reference — optional.
Supported categories include Family, Personal, Rent, Utilities, Education, Bills and Other.
The user can select a supported bank and enter the account number. PaySplit validates account details through the approved provider where account lookup is supported. Where account lookup returns an account name, PaySplit displays it for confirmation before saving. Invalid or unsupported payment details prevent successful creation and display an actionable message.
After entering the Beneficiary details, the user can choose:
Save Beneficiary: create the Beneficiary and return to the Beneficiary experience. The user can create a split rule for it later.
Save Beneficiary and Create Split Rule: create the Beneficiary and proceed directly to the split-rule flow with that Beneficiary selected as the destination.
A Beneficiary can have no more than one split rule. If a rule already exists for the Beneficiary, the user is directed to reconfigure that rule rather than create another one.
Creating a Beneficiary does not initiate a transfer. A saved Beneficiary appears in the Beneficiary list and is available as a split-rule destination. Sensitive account details are protected and masked where appropriate. Users can edit supported details. Critical changes to bank or account details are revalidated where required. Removing a Beneficiary does not delete historical transactions.
FR-13 — View Beneficiary details
Priority: Must have
User story: As a user, I want to open a Beneficiary and see their details, linked rule and transfer history.
Acceptance criteria:
The detail view displays Beneficiary category, bank name, account number masked by default, account name where available, payment narration or reference where provided, date added, and linked split rule if one exists.
The user can edit or remove the Beneficiary where permitted. If no rule exists, the user can create one from the Beneficiary detail view. If a rule exists, the user can view and reconfigure that rule from the detail view. The page shows recent transfers and provides access to the full transfer history. Each transfer can be opened to view its transaction details and receipt. Beneficiaries do not display an internal PaySplit Wallet balance. A separate verification-status section is not required in the Beneficiary detail view.
8.5 Split Rules and Execution
FR-14 — Create a split rule
Priority: Must have
User story: As a user, I want to create a split rule so that PaySplit can distribute my salary to a selected Wallet or Beneficiary according to my instructions.
Acceptance criteria:
The rule-creation form contains:
Rule name — required.
Destination type — Wallet or Beneficiary.
Destination — required selection from the user's saved destinations.
Allocation method — Fixed amount or Percentage.
Allocation value — required.
Priority — required.
Each rule has exactly one destination and one allocation method. Each Wallet or Beneficiary can have no more than one split rule. The system prevents creating a second rule for a destination that already has one. Users who want to allocate to multiple destinations create separate rules for each destination.
If a user starts rule creation from a Wallet or Beneficiary detail view, that destination is preselected. The form validates required fields and invalid allocation values. The user can review the complete rule before activation. The rule is saved against the correct user. A rule cannot execute until required financial eligibility and payment conditions are satisfied.
FR-15 — Configure allocation and priority
Priority: Must have
User story: As a user, I want to choose how much salary goes to each destination and set the order in which my rules execute.
Acceptance criteria:
The user can choose either Fixed amount or Percentage.
Fixed amount rules specify an amount.
Percentage rules specify a percentage of the original confirmed salary payment.
Percentage calculations use the original eligible salary amount before any split rules are executed.
The percentage calculation base does not reduce after a higher-priority rule executes.
Priority determines execution order, with Priority 1 being the highest and Priority 10 being the lowest.
Rules execute in ascending priority order.
If two rules have the same priority, the earlier-created rule executes first.
The user can change a rule's priority.
The rule list displays the current priority order.
Priority cannot override KYC, payment authorisation, available-funds or transaction-limit restrictions.
The system prevents total successful allocations from exceeding funds available for distribution.
FR-16 — Review and activate a split rule
Priority: Must have
User story: As a user, I want to review my split rule before activating it so that I understand where my salary will go.
Acceptance criteria:
The review displays the rule name, destination, category where applicable, allocation method, allocation value and priority.
The user must explicitly confirm activation.
Missing fields and invalid allocation values prevent activation.
If required KYC or payment authorisation is incomplete, the system blocks financial execution and explains why.
Saving a draft does not initiate a financial transaction.
The user can edit or cancel before activation.
FR-17 — View and manage split rules
Priority: Must have
User story: As a user, I want to view and manage my split rules so that I can control how my salary is distributed.
Acceptance criteria:
The rules list displays rule name, destination, allocation method and value, priority and status. The user can view All, Active, Paused and Draft rules where applicable. The user can open a rule to inspect its complete configuration and execution history.
The user can edit, pause, resume or delete a rule where permitted. A user can reconfigure a destination’s existing rule from that destination’s detail view. Pausing a rule prevents future executions after the pause takes effect. Deleting a rule does not delete historical execution records or transactions. A rule that cannot execute due to verification, funds or provider issues is not misleadingly displayed as fully operational.
FR-18 — Execute automatic and manual splits
Priority: Must have
User story: As a user, I want PaySplit to execute my active split rules automatically when my salary arrives, and allow me to initiate a split manually when eligible funds are available.
Acceptance criteria:
Automatic execution
A confirmed and available salary payment triggers the automatic split process for the applicable pay cycle.
Only active rules are considered.
Rules are evaluated in priority order.
The same salary payment or pay cycle cannot trigger duplicate split execution.
The system checks available funds, eligibility, limits and payment permissions before execution.
The system records each rule execution and its resulting transaction.
Pending or failed allocations are not counted as successful allocations.
Provider timeouts are reconciled before potentially duplicate retries.
Manual Run Now
The user can initiate a split using a Run Now action.
Run Now evaluates active rules against eligible salary funds currently available and not previously allocated.
The system must not allocate the same funds more than once.
The user is shown a review of the rules and expected allocations before confirming the manual execution.
The system validates available funds and other applicable restrictions before proceeding.
A manual execution is recorded separately from an automatic execution.
Manual execution must not cause the same salary payment to be split again.
The user receives a clear result showing successful, pending, failed and skipped allocations.
FR-19 — Handle insufficient funds and remaining salary
Priority: Must have
User story: As a user, I want PaySplit to handle insufficient salary funds predictably so that my allocations do not exceed the money I received.
Acceptance criteria:
PaySplit evaluates rules in priority order.
Each rule is checked against funds remaining after previous successful allocations.
A fixed-amount rule is executed only if its full requested amount is available.
If the full amount is unavailable, the rule is skipped rather than partially fulfilled.
A skipped rule is recorded as Skipped — Insufficient Funds, with its requested and available amounts.
The system continues evaluating subsequent rules against the remaining available funds.
Percentage-based rules calculate their requested amount from the original confirmed salary payment, but must still pass the available-funds check when their turn arrives.
The overall split is marked Successful when all applicable allocations succeed; Partially Completed when at least one allocation succeeds but another is skipped or fails; Failed when no allocation succeeds and the execution cannot complete; and Pending when relevant transactions are awaiting confirmation.
Any salary remaining after execution stays in the dedicated salary collection account.
The remaining amount is not automatically moved to a Wallet or Beneficiary.
Rounding must follow a consistent rule and must never cause allocations to exceed available funds.
FR-20 — View split execution history and details
Priority: Must have
User story: As a user, I want to view previous salary splits and their allocation breakdowns so that I understand what happened during each pay cycle.
Acceptance criteria:
The Split History displays each execution with execution date, salary amount received or used, total allocated to Wallets, total transferred to Beneficiaries, remaining salary and overall execution status.
The user can open an execution to view its full breakdown. The breakdown shows each rule, destination, requested amount, actual amount, priority and status. Skipped rules show the reason. Pending and failed transfers show their latest available status. The user can access related transaction details and receipts. Historical split records remain available even if a rule or destination is later edited or deleted.
8.6 Dashboard and Transaction History
FR-21 — View the dashboard
Priority: Must have
User story: As a user, I want to see a clear overview of my salary, allocations, balances and upcoming split so that I can understand my financial position.
Acceptance criteria:
The dashboard provides a summary of dedicated salary account details and current balance, salary received over a clearly labelled period, total amount successfully allocated, total Wallet balance, salary remaining in the collection account, next expected salary date and split date, recent split activity, Wallets and their available balances, recent transactions and their statuses, and verification or setup prompts when action is required.
Salary account details can be copied or shared. The expected salary date is clearly labelled as expected, not confirmed. The dashboard distinguishes salary received from internal Wallet allocations and external Beneficiary transfers. Internal allocations must not be counted as new incoming money. Dashboard values agree with authoritative financial records. Pending and failed transactions must not be represented as successful balance increases. Users without a salary account or required setup receive an appropriate prompt. A relevant Run Now action is available when the user has eligible, unallocated salary funds.
FR-22 — View transaction history
Priority: Must have
User story: As a user, I want to view all my financial transactions in one place so that I can track every movement of my salary.
Acceptance criteria:
The central transaction history includes salary received, automatic Wallet allocations, Beneficiary transfers, Wallet-to-salary-account movements, applicable fees, refunds and reversals, and failed, pending and retrying transactions.
Each transaction displays transaction reference, description, transaction type, category or destination, source, destination, date and time, amount and status.
Users can filter by transaction type, status, Wallet or Beneficiary, and date range; search available descriptions and transaction references; open a transaction to inspect its full details; access receipts for supported completed transactions; and download account statements in CSV or PDF.
Failed and reversed transactions remain visible for traceability. Duplicate provider events must not create duplicate transaction records.
FR-23 — View transaction details and receipts
Priority: Must have
User story: As a user, I want to open a transaction and access its receipt so that I have a reliable record of each financial movement.
Acceptance criteria:
The transaction detail view displays transaction reference, transaction type, amount, current status, date and time, source account or Wallet, destination account, Wallet or Beneficiary where applicable, related split rule or execution where applicable, payment provider reference where available, and applicable fees.
Failed transactions display a reason or next step where supported. An uncertain provider response is not presented as a definitive failure. A receipt is available for successful transactions where supported. The receipt contains the relevant transaction reference, amount, date, source, destination and status. Users can download or share available receipts. Receipts must reflect the authoritative transaction record. Users can download account statements in CSV or PDF for a selected period. Statement totals must reconcile with the underlying transaction records.
8.7 Settings and Notifications
FR-24 — Manage notification preferences
Priority: Must have
User story: As a user, I want to manage optional notifications so that I receive useful updates about my account and transactions.
Acceptance criteria:
Settings includes a Notification Preferences section. Supported channels may include email, push notifications and SMS, depending on launch capabilities.
The following transactional email notifications are supported:
Welcome and email verification.
Verification result.
Salary received.
Receipt for each successful disbursement.
Failed-transfer alert.
Monthly split summary.
Users can manage optional notification preferences where supported. Mandatory security, legal, compliance and service notices are distinguished from optional notifications. Duplicate notifications for the same event are avoided. Sensitive identity and account information is not unnecessarily exposed in notifications. Notification preferences do not change the execution or status of financial transactions.
FR-25 — Manage profile, salary account and settings
Priority: Must have
User story: As a user, I want to manage my profile, salary account and account preferences so that my information remains accurate.
Acceptance criteria:
Users can view and update supported profile information, view their verification status and any required next steps, view and copy their dedicated salary account details, and set or change their expected salary date.
Sensitive changes require appropriate confirmation or authentication. The interface explains the impact of consequential account changes. Account closure follows the applicable policy and preserves required financial records.
8.8 Security, Ledger and Reliability
FR-26 — Protect user data and enforce access controls
Priority: Must have
User story: As a user, I want my personal and financial information protected from unauthorised access.
Acceptance criteria:
Users can access only resources they are authorised to view or change. Backend access controls apply to Wallets, Beneficiaries, split rules, salary accounts and transactions. Sensitive identity and payment details are masked where appropriate. Secrets and provider credentials are not exposed in client applications or ordinary logs. Sensitive operations are auditable. Unauthorised access attempts are rejected.
FR-27 — Maintain an accurate double-entry ledger
Priority: Must have
User story: As PaySplit, I must maintain a reliable and auditable record of every financial movement and account balance.
Acceptance criteria:
Every financial movement is represented in the ledger. The ledger uses a double-entry accounting model. Every transaction has a unique reference. Salary receipts, internal Wallet allocations, Wallet-to-salary-account movements and external Beneficiary transfers are distinguishable. Ledger entries balance according to the accounting model. Pending, successful, failed and reversed transactions are represented accurately. Reversals and refunds create appropriate corresponding ledger entries rather than silently overwriting historical records. Wallet balances and salary account balances are derived from authoritative ledger records. Transaction history, dashboard balances and split execution records remain consistent. Financial records are retained according to applicable policies.
FR-28 — Prevent duplicate execution and handle transfer failures safely
Priority: Must have
User story: As a user, I want salary splits and transfers to be safe and reliable so that my money is not allocated or paid twice.
Acceptance criteria:
Each salary payment has a unique reference. The same salary payment cannot trigger duplicate automatic split executions. The same pay-cycle execution cannot be processed twice. Each external transfer has a unique idempotency reference. Retrying a transfer must not create a second payment to the same Beneficiary for the same instruction. Pending or uncertain provider responses must be reconciled before retrying. Failed transfers must be handled without leaving incorrect permanent balance deductions. The system records retry attempts and their outcomes. Provider delays and outages do not result in misleading transaction statuses. Every execution and transfer can be traced to the originating salary payment and split rule.
8.9 Admin
FR-29 — Authenticate and manage admin access
Priority: Must have
User story: As an authorized PaySplit administrator, I want to securely access the admin dashboard and manage my account.
Acceptance criteria:
The admin dashboard is separate from the customer-facing dashboard and accessible only to authorized administrators.
Administrators can sign in using their admin credentials.
Administrators can initiate a forgot-password flow and securely reset their password.
The system protects admin access using appropriate authentication, session and access-control measures.
Admin access and sensitive administrative actions are logged.
Customer accounts cannot access admin functionality.
FR-30 — View platform users and user details
Priority: Must have
User story: As an authorized administrator, I want to view registered users and their verification status so that I can understand platform activity and identify users eligible for salary pay-in testing.
Acceptance criteria:
The admin dashboard displays:
Total registered users.
Number of verified users.
Number of unverified users.
Total salary paid through PaySplit, based on confirmed salary receipts.
The administrator can search for and open a registered user. The user list clearly distinguishes verification status. Only users who are verified and have a successfully provisioned salary account are eligible for an admin-initiated salary pay-in. Users who are not eligible must not be selectable for that action, and the reason must be clear.
The user detail view displays the user’s profile and verification status, salary account details, salary transactions, Wallets, Beneficiaries, split rules and split execution history, subject to the administrator’s permissions.
FR-31 — View salary transactions and destination configuration
Priority: Must have
User story: As an authorized administrator, I want to inspect salary transactions, Wallets, Beneficiaries and split rules for each user so that I can review how salary is configured and processed.
Acceptance criteria:
The administrator can view all salary transactions across the platform.
The administrator can filter or search salary transactions by user, date and status where supported.
The administrator can open a salary transaction to inspect its details and provider reference where available.
For a selected user, the administrator can view all their Wallets and Beneficiaries.
The administrator can view each destination’s category and relevant details, with sensitive account data appropriately masked.
The administrator can view each destination’s linked split rule, including allocation method, value, priority and status.
The administrator can see whether each rule was executed for a salary payment and inspect the result, including successful, pending, failed or skipped status and applicable reason.
Historical transactions and execution records remain available if a user later edits or removes a destination or rule.
FR-32 — Initiate and review salary pay-ins
Priority: Must have
User story: As an authorized administrator, I want to initiate a salary pay-in to a verified user’s PaySplit salary account and inspect the resulting split so that I can test the end-to-end salary and split flow.
Acceptance criteria:
The administrator can select only a verified user with a successfully provisioned salary account.
Before initiating a pay-in, the administrator can review the selected user’s salary account and active split rules, including destination, allocation method, value and priority.
The administrator can enter a salary amount and initiate a pay-in to the selected user’s salary account through the payment provider.
The pay-in must exercise the provider event flow used to confirm an incoming salary payment.
Once the pay-in is confirmed, PaySplit processes the user’s active split rules using the same split logic as the customer flow.
The dashboard displays the amount submitted and confirmed, each rule’s requested and allocated amount, destination, allocation status, skipped-rule reason where applicable, remaining salary and overall split status.
The administrator can open a run to inspect its details and outcome.
Each run is recorded with the selected user, amount, administrator, timestamp, provider reference and result.
The dashboard must not imply that a pay-in or split succeeded until the relevant provider and PaySplit processing results are confirmed.
Administrative test activity must be isolated according to the configured provider environment and must not be represented as a live customer salary receipt unless it is one.
FR-33 — Manage admin profile and settings
Priority: Must have
User story: As an administrator, I want to manage my profile and password so that my account information remains current and secure.
Acceptance criteria:
The admin settings area allows the administrator to:
View and edit first name.
View and edit last name.
View and edit phone number.
Change or reset their password through the approved password-management flow.
Sensitive changes require appropriate confirmation or authentication. Changes to admin account settings are recorded in the audit log.
9. Core Business Rules
9.1 Salary Account and Expected Salary Date
Each eligible user receives a dedicated virtual collection account intended for salary payments. The salary collection account is the primary funding source for PaySplit v1. Users provide the account details to their employer or payroll department.
The expected salary date is a user-provided estimate of when monthly salary normally arrives. It helps PaySplit display the next expected salary and split date; it does not trigger a financial transaction. Automatic splitting begins only after a salary payment is confirmed and funds are available for distribution.
Salary received, allocated funds and remaining salary must be displayed separately.
9.2 Split Rules, Priority and Fund Availability
Rule configuration: Each rule has one destination, one allocation method (Fixed amount or Percentage), an allocation value and a priority.
One rule per destination: Each Wallet or Beneficiary can have no more than one split rule. To allocate salary to multiple destinations, users create a separate rule for each destination. Users reconfigure an existing destination’s rule rather than creating another one for the same destination.
Rule priority: Priority 1 is the highest. Rules execute in ascending priority order. Where priorities are equal, the earlier-created rule executes first.
Percentage calculation: Percentage-based rules calculate allocations from the original confirmed salary amount before any rules are executed.
Available funds: Each rule is evaluated against funds remaining after previous successful allocations. Total allocations must never exceed available funds.
Insufficient funds: If remaining funds cannot cover a rule's full requested allocation, that rule is skipped rather than partially executed. The system records the requested and available amounts and continues evaluating subsequent rules.
Execution status: A split is Partially Completed when some allocations succeed and others are skipped or fail. A split is Successful when all applicable allocations succeed.
Remainder: Any salary remaining after split execution stays in the dedicated salary collection account. It is not automatically allocated elsewhere.
Rounding: Amount calculations must use a consistent rounding method and must never cause allocations to exceed available funds.
Pending transfers: An external transfer with a pending or uncertain outcome must be reconciled before retrying or making potentially committed funds available for another allocation.
Duplicate prevention: A salary payment or pay cycle must not trigger duplicate executions.
9.3 Wallets, Beneficiaries and Money Movement
Wallets are internal PaySplit destinations.
Beneficiaries are external recipients.
Wallets receive money through automatic salary allocations in v1.
Manual external funding of Wallets is not included in v1.
A Wallet may optionally have a target amount.
When a target is set, progress is based on the Wallet’s current balance compared with the target.
A Wallet target is informational and does not lock funds or change split execution.
Each Wallet and Beneficiary can have no more than one split rule.
Users can save a Wallet or Beneficiary without creating a split rule, or save it and proceed directly to rule creation.
Users may move eligible Wallet funds back to their own salary account only where the approved provider and operating model support this movement.
Moving funds from a Wallet to the salary account is recorded as an internal movement, not an external Beneficiary transfer.
Beneficiary transfers are external payments and must be reconciled against provider results.
Removing a Wallet or Beneficiary must not delete its financial history or silently redirect existing rules.
9.4 Automatic and Manual Split Execution
Automatic splits run when confirmed salary funds are available for the applicable pay cycle. The expected salary date does not independently trigger execution.
Run Now evaluates active rules against eligible, unallocated salary funds currently available. Funds already allocated or committed to pending transactions must not be allocated again. Each execution must have a unique reference and be traceable to its source funds. Manual execution must not cause the same salary funds to be split twice.
9.5 Verification and Eligibility
Email verification and KYC are separate processes. Email verification allows account access but does not automatically grant permission to perform restricted financial actions. The backend enforces all applicable verification and transaction restrictions. Overall KYC status cannot be Approved until mandatory identity and liveness stages, where required, have passed. A user may create permitted configurations before KYC approval, but restricted financial execution remains blocked.
10. UX and Content Requirements
The design should be clear and consistent across desktop and mobile without prescribing a rigid navigation layout.
10.1 Dashboard
The dashboard should provide a clear summary of dedicated salary account details, salary account balance, salary received for the selected period, total successfully allocated, total Wallet balance, salary remaining in the collection account, next expected salary and split date, recent split activity, Wallet balances, recent transactions and statuses, and verification or setup prompts where action is required.
The dashboard must distinguish expected values from confirmed transactions and must not double-count internal allocations as new income.
10.2 Split Rules and Split History
The Split experience should allow users to view and manage configured rules; see each rule’s destination, allocation method, amount or percentage, priority and status; create, edit, pause and delete rules; see the next expected salary and split date; initiate Run Now when eligible funds are available; and review past split executions.
A split rule is the user's instruction. A split execution is the actual processing of those instructions against available salary funds. These must be presented as distinct records.
An individual split execution should show the salary amount, successful Wallet allocations, Beneficiary transfers, skipped rules, pending or failed transactions and salary remaining.
10.3 Wallets
Wallets should display their name, category, available balance and relevant activity. Wallet creation should allow the user to optionally set a target amount. An individual Wallet view should show its balance, target and progress where configured, total allocations received, movements back to the salary account, linked split rule and transaction history.
The Wallet detail view should let the user create a rule if none exists, or reconfigure the existing rule if one exists. Users should be able to edit or remove the Wallet target. Manual external funding and direct external withdrawals are not part of v1.
10.4 Beneficiaries
The Beneficiary experience should display the recipient's name, category, bank and masked account number. The individual Beneficiary view should show payment details, linked split rule and transfer history. It should allow rule creation when no rule exists and reconfiguration when one already exists. A separate verification-status section is not required.
10.5 Transactions, Receipts and Statements
The transaction history should clearly distinguish salary received, Wallet allocations, Beneficiary transfers and Wallet-to-salary-account movements. Users should be able to search, filter and inspect transactions. Each supported completed transaction should have an accessible receipt. Users should also be able to download account statements in CSV or PDF.
10.6 Admin Dashboard
The admin dashboard should be separate from the customer-facing PaySplit dashboard and available only to authorized administrators.
The admin experience should provide:
Admin sign-in and forgot-password flow.
Overview of total registered users, verified users, unverified users and total confirmed salary paid.
Searchable user list with verification status.
Eligibility indication for salary pay-in testing; only verified users with a provisioned salary account can be selected.
User details showing salary transactions, Wallets, Beneficiaries, split rules and execution outcomes.
Platform-wide salary transaction history with search and filters.
A salary pay-in flow for a selected eligible user.
A resulting split breakdown showing each rule’s destination, requested and allocated amount, status or skip reason, and remaining salary.
A history of admin-initiated runs, with the ability to open each run and inspect its details.
Admin settings for first name, last name, phone number and password management.
The dashboard must show confirmed outcomes and distinguish pending, failed and successful activity. Administrative actions must be auditable.
10.7 Forms and Empty States
Wallet creation should use a short form with name, category and optional target amount and description. After entering details, the user can save the Wallet or save and create a split rule.
Beneficiary creation should use a short form with name, category, bank, account number, optional narration and account-name lookup where supported. After entering details, the user can save the Beneficiary or save and create a split rule.
Split-rule creation should collect the rule name, destination, fixed amount or percentage, priority and review confirmation. The destination should be preselected when the user starts from a Wallet or Beneficiary detail view. If the destination already has a rule, the user should be taken to that rule for reconfiguration.
Major screens should provide useful empty, loading and error states, including:
No Wallets created.
No Beneficiaries saved.
No split rules created.
No salary received yet.
Salary account provisioning pending.
Salary expected but not received.
No transactions available.
KYC action required.
Provider temporarily unavailable.
Split pending, partially completed or failed.
Transfer pending or failed.
No admin test runs yet.
Messages should explain what happened and the next permitted action without promising that a retry will always succeed.
11. Non-Functional Requirements
11.1 Security and Privacy
Sensitive data must be protected in transit and at rest as appropriate. Access to identity and financial records must follow least-privilege principles. Sensitive identifiers must be masked where appropriate. Identity and biometric data must follow applicable retention, access and deletion policies. Sensitive actions must be auditable. Payment credentials and provider secrets must be protected from client-side exposure. Admin access and actions must be restricted to authorized administrators.
11.2 Financial Reliability and Consistency
Financial events and execution requests must be idempotent. The system must handle delayed, duplicated and out-of-order provider events. Transaction states must not regress incorrectly after finalisation. Uncertain transfer outcomes must be reconciled before retrying. Balances, split records and transaction history must use consistent authoritative ledger records. The system must prevent the same salary funds from being allocated more than once.
11.3 Performance and Accessibility
Screens should load responsively and provide clear loading feedback. Forms must provide accessible labels, validation and error messages. Desktop transaction tables should adapt to compact mobile transaction lists. Dates and amounts must be formatted consistently. Users should be able to identify pending, completed, partially completed, failed and reversed transactions clearly.
11.4 Regional Adaptability
The product should support configuration of supported countries and currencies, KYC fields and providers, identity documents and verification challenges, liveness requirements, payment rails, limits and fees, virtual account capabilities, notification channels, and required legal and regulatory disclosures.
12. Dependencies
An approved identity-verification provider for Nigeria.
Regional KYC providers for each international market launched.
A liveness-check provider or supported capability.
A provider capable of provisioning dedicated virtual salary collection accounts.
A provider-supported way to identify and confirm incoming salary payments.
A supported payout or transfer provider for Beneficiary payments.
Provider support and an approved operating model for moving Wallet funds back to the salary account.
An approved operating model for receiving, holding, allocating and paying out funds.
Regulatory and compliance review for each jurisdiction.
A double-entry financial ledger and reconciliation process.
Email delivery and supported notification services.
Receipt and statement generation capability.
Admin authentication and role-based access controls.
Provider capabilities, production eligibility, fees, account structures, fund availability and legal requirements must be confirmed before committing to launch.
13. Risks and Mitigations
Risk
Potential impact
Mitigation
Salary account provisioning is unavailable
Users cannot receive salary through PaySplit
Confirm provider eligibility and account provisioning before launch
Incoming salary events are delayed or duplicated
Incorrect or duplicate allocations
Use unique payment references, idempotency and reconciliation
Salary arrives later than expected
Users may misunderstand the expected split date
Clearly distinguish expected dates from confirmed salary receipts
Conflicting split rules
Requested allocations exceed available salary
Enforce one rule per destination and apply explicit priority and insufficient-funds rules
Percentage calculation is ambiguous
Allocations differ from user expectations
Use the original confirmed salary payment as the percentage base
Insufficient salary
Some rules cannot be fulfilled
Skip rules that cannot be fully funded and record the reason
Beneficiary transfer fails or is delayed
Incorrect balances or duplicate payments
Reconcile provider status before retrying
Wallet-to-salary movement is unsupported
Users may be unable to move allocated funds back
Confirm provider support before promising the feature
KYC provider or liveness failure
Users cannot complete verification
Provide accurate statuses, safe retries and support guidance
Restricted actions are enforced only in the interface
Unverified users may initiate restricted actions
Enforce eligibility on the backend
Ledger and balance mismatch
Users lose confidence in financial records
Use double-entry accounting and reconciliation
Wallet target is misunderstood as locked savings
Users may expect funds to be unavailable for spending or movement
Clearly state that the target is informational and does not lock funds
Unauthorized admin access
Exposure of user and financial information
Restrict admin access
International requirements differ
Incorrect identity fields or unsupported methods
Use jurisdiction-specific configuration and launch only supported markets

14. Open Decisions Before Production Release
The following decisions require product, engineering, compliance or provider confirmation:
Salary account provider: Which provider will provision dedicated virtual salary accounts for users?
Salary confirmation: What exact provider state confirms that salary is available for allocation?
Salary identification: How will PaySplit distinguish the user's salary payment from other credits if other credits reach the collection account?
Wallet-to-salary movement: Does the provider support an internal transfer from a Wallet balance back to the user's dedicated salary account? What fees, limits and settlement times apply?
Equal priority: Confirm whether earlier-created rules remain the tie-breaker when two rules have equal priority.
KYC provider configuration: Confirm the exact Nigeria BVN/NIN verification and code-delivery process, and the supported liveness integration.
International launch markets: Confirm which countries and identity documents are supported at launch.
Transaction limits and fees: Confirm applicable limits, fees and additional authentication requirements for each payment rail.
Statements: Confirm the statement periods, CSV/PDF format and required transaction fields.
15. Definition of Done
PaySplit v1 is ready for release when:
Users can register with first name, last name, email, password and confirm password.
Email verification works reliably.
Users can access the dashboard after email verification and resume onboarding.
Country and phone number are collected during profile setup.
Nigeria supports the configured BVN-or-NIN flow and common liveness stage where required.
International KYC fields are configured for supported jurisdictions.
Users cannot perform restricted financial actions before completing required verification and eligibility checks.
Eligible users can obtain a dedicated virtual salary collection account.
Salary account details are displayed accurately and can be copied or shared.
Users can set and edit their expected monthly salary date.
The expected date does not independently trigger a split.
Users can create and manage categorised Wallets and Beneficiaries.
Wallets support an optional target amount, and target progress is correctly calculated and displayed when configured.
Users can save a Wallet or Beneficiary without creating a rule, or save it and proceed directly to rule creation.
Each Wallet or Beneficiary can have no more than one split rule.
Users can create, view and reconfigure the existing rule from the destination’s detail view.
Users can create and manage fixed-amount and percentage split rules with priorities.
Percentage calculations use the original confirmed salary payment as their base.
Automatic salary splits and manual Run Now work without duplicate allocation.
Insufficient funds, skipped rules and salary remainder are handled as documented.
Remaining salary stays in the salary collection account.
Supported Wallet-to-salary-account movements are recorded accurately.
The dashboard displays consistent salary, allocation and balance information.
Transaction history includes all relevant financial movements with accurate statuses and traceable references.
Users can inspect transaction details and access downloadable receipts.
Users can download CSV and PDF statements.
Wallet and Beneficiary detail pages show the correct information, linked rule and activity.
Transactional email notifications work for the agreed events.
Authorized administrators can sign in, reset their password and manage their profile.
Admins can view registered users, verification status and confirmed salary totals.
Admins can inspect salary transactions, user destinations, split rules and execution outcomes.
Admins can initiate a salary pay-in only for a verified user with a provisioned salary account and inspect the resulting split.
Admin-initiated runs are traceable and their outcomes are accurately represented.
The double-entry ledger maintains accurate, auditable records.
Duplicate events, provider timeouts, failed transfers and reversals are handled safely.
Security, access control, privacy, reconciliation and applicable compliance reviews are complete.
Success metrics have defined instrumentation, reporting windows and accountable owners; reliability metrics have passed launch thresholds.
All Must-have functional requirements and acceptance criteria have passed the applicable functional, integration and end-to-end tests.

