#!/usr/bin/env bash
#
# demo.sh — end-to-end walkthrough of the PaySplit API against a local server.
#
# Flow:
#   1.  wait for the server
#   2.  register a User, verify their email, log in
#   3.  KYC (BVN) — approved under the fake provider, which provisions the
#       Salary Account
#   4.  read the Salary Account
#   5.  add a Beneficiary
#   6.  Admin: create a Salary Pay-in, then simulate its credit. This is the
#       Salary Payment the Split Engine runs against, so it happens before the
#       split run.
#   7.  create and activate a Split Rule, then Run Now
#   8.  read the beneficiary Transfer the execution created
#   9.  list transactions and fetch a receipt
#
# Prerequisites
#   * PostgreSQL running. The server applies migrations on startup.
#   * A server started with the FAKE payment provider and PAYMENT_WEBHOOK_SECRET
#     set. simulate-credit needs both: it signs a charge.success event with the
#     adapter and pushes it through the real webhook handler, so it answers 409
#     when no payment webhook secret is configured. Under PAYMENT_PROVIDER=
#     paystack the real adapter cannot sign an event at all, so simulate-credit
#     is unavailable there too — this demo therefore runs on fake providers.
#   * An admin account. The Salary Pay-in is an admin action and there is no
#     admin self-signup.
#   * psql and python3 on PATH. psql reads the verification token out of the
#     transactional outbox: with EMAIL_PROVIDER=fake the message is only ever
#     written to the database, and no endpoint returns the token.
#
# Start the server, then run this script:
#
#   APP_ENV=development \
#   PAYMENT_PROVIDER=fake VERIFICATION_PROVIDER=fake EMAIL_PROVIDER=fake \
#   PAYMENT_WEBHOOK_SECRET=demo-payment-webhook-secret \
#   ADMIN_EMAIL=admin@paysplit.test ADMIN_PASSWORD=AdminPass12345 \
#   DATABASE_URL='postgres://postgres:postgres@localhost:5432/paysplit?sslmode=disable' \
#   go run ./cmd/api &
#
#   ADMIN_EMAIL=admin@paysplit.test ADMIN_PASSWORD=AdminPass12345 ./demo.sh
#
# Optional environment:
#   BASE_URL             default http://localhost:8080
#   API_URL              default $BASE_URL/api/v1 (the router mounts /api/v1)
#   DATABASE_URL         default the local development database
#   ADMIN_EMAIL          required; the admin seeded from server configuration
#   ADMIN_PASSWORD       required
#   PAY_IN_MINOR         default 600000 (kobo) credited by the Salary Pay-in
#   RULE_FIXED_MINOR     default 100000 (kobo) taken by the Split Rule
#   TRANSFER_TIMEOUT     seconds to wait for the Transfer to settle; default 120
#   CHECK_SEED           default 1; set to 0 to skip the seeded-account login
#
set -euo pipefail

BASE_URL="${BASE_URL:-http://localhost:8080}"
# The versioned contract is mounted at /api/v1 (internal/httpapi/router.go);
# /healthz, /readyz, /docs and /openapi.yaml sit at the root instead.
API_URL="${API_URL:-$BASE_URL/api/v1}"
DATABASE_URL="${DATABASE_URL:-postgres://postgres:postgres@localhost:5432/paysplit?sslmode=disable}"
PAY_IN_MINOR="${PAY_IN_MINOR:-600000}"
RULE_FIXED_MINOR="${RULE_FIXED_MINOR:-100000}"
TRANSFER_TIMEOUT="${TRANSFER_TIMEOUT:-120}"
CHECK_SEED="${CHECK_SEED:-1}"

# The demo registers a throwaway User each run so it can be re-run against a
# database that already holds one.
RUN_ID="$(date +%s)-$$"
DEMO_EMAIL="demo-${RUN_ID}@paysplit.test"
# auth.ValidatePassword requires 12-128 characters with at least one letter and
# one digit, so the obvious "password123" is rejected with 422.
DEMO_PASSWORD="DemoPass12345"

# Colours for output.
if [ -t 1 ]; then
  RED='\033[0;31m'; GREEN='\033[0;32m'; YELLOW='\033[1;33m'; BLUE='\033[0;36m'; NC='\033[0m'
else
  RED=''; GREEN=''; YELLOW=''; BLUE=''; NC=''
fi

step() { printf "\n${BLUE}== %s ==${NC}\n" "$1"; }
ok()   { printf "   ${GREEN}[ok]${NC} %s\n" "$1"; }
note() { printf "       %s\n" "$1"; }
warn() { printf "   ${YELLOW}[!]${NC} %s\n" "$1"; }
die()  { printf "\n${RED}ERROR:${NC} %s\n" "$1" >&2; exit 1; }

# ---------------------------------------------------------------------------
# Helpers
# ---------------------------------------------------------------------------

# Wait for the server to be ready. /healthz answers {"status":"ok"} at the
# root, outside the versioned API base path.
wait_for_server() {
  local max_attempts=30
  local attempt status
  for attempt in $(seq 1 "$max_attempts"); do
    status="$(curl -s -o /dev/null -w '%{http_code}' --max-time 2 "$BASE_URL/healthz" 2>/dev/null || true)"
    if [ "$status" = "200" ]; then
      ok "Server is ready at $BASE_URL"
      return 0
    fi
    sleep 1
  done
  die "Server did not become ready after $max_attempts seconds (last status: ${status:-none}). Is it running on $BASE_URL?"
}

# request METHOD URL [curl args...]
# Performs the call and sets RESP_STATUS and RESP_BODY.
request() {
  local method="$1" url="$2"
  shift 2
  local body_file
  body_file="$(mktemp)"
  RESP_STATUS="$(curl -sS -o "$body_file" -w '%{http_code}' -X "$method" "$url" "$@" 2>/dev/null)" \
    || die "Could not reach $method $url"
  RESP_BODY="$(cat "$body_file")"
  rm -f "$body_file"
}

# expect STATUS DESCRIPTION — fails the demo with the response body attached.
expect() {
  local want="$1" what="$2"
  if [ "$RESP_STATUS" != "$want" ]; then
    printf '%s\n' "$RESP_BODY" >&2
    die "$what: expected HTTP $want, got HTTP $RESP_STATUS"
  fi
  ok "$what (HTTP $RESP_STATUS)"
}

# jget DOTTED.PATH — read a value out of RESP_BODY. Lists are indexed by
# number, so "transactions.0.id" walks transactions[0].id.
jget() {
  RESP_BODY="$RESP_BODY" python3 -c '
import json, os, sys

path = sys.argv[1].split(".")
try:
    data = json.loads(os.environ["RESP_BODY"])
    for key in path:
        data = data[int(key)] if isinstance(data, list) else data[key]
except (KeyError, IndexError, TypeError, ValueError) as exc:
    sys.stderr.write("jget: cannot read %r: %s\n" % (sys.argv[1], exc))
    raise SystemExit(1)

if data is None:
    print("")
elif isinstance(data, str):
    print(data)
else:
    print(json.dumps(data))
' "$1"
}

# jget_or DOTTED.PATH — like jget but yields an empty string when the path is
# absent, for optional fields.
jget_or() { jget "$1" 2>/dev/null || true; }

# verification_token EMAIL — the token registration queued in the outbox. The
# fake email provider never leaves the process, and the outbox row is written
# in the same transaction as the User, so this is the documented dev route.
verification_token() {
  psql "$DATABASE_URL" -q -tA -c \
    "SELECT payload->>'token' FROM outbox
      WHERE type = 'email_verification' AND recipient = '$1'
      ORDER BY created_at DESC LIMIT 1;" 2>/dev/null | tr -d '[:space:]'
}

# ---------------------------------------------------------------------------
# Preflight
# ---------------------------------------------------------------------------
step "Preflight"
command -v curl    >/dev/null 2>&1 || die "curl is required"
command -v python3 >/dev/null 2>&1 || die "python3 is required"
command -v psql    >/dev/null 2>&1 || die "psql is required to read the email verification token from the outbox"
[ -n "${ADMIN_EMAIL:-}" ]    || die "ADMIN_EMAIL is required: the Salary Pay-in is an admin action and there is no admin self-signup"
[ -n "${ADMIN_PASSWORD:-}" ] || die "ADMIN_PASSWORD is required alongside ADMIN_EMAIL"
ok "Base URL      $BASE_URL"
ok "API base      $API_URL"
ok "Demo account  $DEMO_EMAIL / $DEMO_PASSWORD"

wait_for_server

# ---------------------------------------------------------------------------
# 1. Register, verify the email, log in
# ---------------------------------------------------------------------------
step "1. Register a User"
request POST "$API_URL/auth/register" \
  -H 'Content-Type: application/json' \
  -d "{\"first_name\":\"Ada\",\"last_name\":\"Lovelace\",\"email\":\"$DEMO_EMAIL\",\"password\":\"$DEMO_PASSWORD\",\"confirm_password\":\"$DEMO_PASSWORD\"}"
expect 201 "Registered $DEMO_EMAIL"
note "user id $(jget user.id)"

step "2. Verify the email address"
# Gated actions (Salary Account, Run Now, activating Split Rules) need an
# approved Verification Status, and a real User cannot act before confirming
# the address, so this runs before anything else.
VERIFY_TOKEN="$(verification_token "$DEMO_EMAIL")"
[ -n "$VERIFY_TOKEN" ] || die "No verification token in the outbox for $DEMO_EMAIL. Is EMAIL_PROVIDER=fake writing to $DATABASE_URL?"
request POST "$API_URL/auth/verify-email" \
  -H 'Content-Type: application/json' \
  -d "{\"token\":\"$VERIFY_TOKEN\"}"
expect 200 "Email verified"
note "email_verified_at $(jget user.email_verified_at)"

step "3. Log in"
request POST "$API_URL/auth/login" \
  -H 'Content-Type: application/json' \
  -d "{\"email\":\"$DEMO_EMAIL\",\"password\":\"$DEMO_PASSWORD\"}"
expect 200 "Logged in"
ACCESS_TOKEN="$(jget access_token)"
USER_ID="$(jget user.id)"
[ -n "$ACCESS_TOKEN" ] || die "Login returned no access_token"
note "user id $USER_ID"

# ---------------------------------------------------------------------------
# 4. KYC, then the Salary Account it provisions
# ---------------------------------------------------------------------------
step "4. Start KYC verification (BVN)"
request POST "$API_URL/kyc/start" \
  -H "Authorization: Bearer $ACCESS_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"identifier_type":"bvn","identifier":"12345678901","selfie_base64":"ZHVtbXktc2VsZmll"}'
expect 200 "KYC submitted"
KYC_STATUS="$(jget kyc.status)"
note "KYC status: $KYC_STATUS"

request GET "$API_URL/kyc/status" -H "Authorization: Bearer $ACCESS_TOKEN"
expect 200 "KYC status read"
[ "$(jget kyc.status)" = "approved" ] || die "KYC did not reach approved under the fake provider (status: $(jget kyc.status))"

step "5. Salary Account"
# Provisioned by the payment provider as a side effect of KYC approval, so this
# is a read, not a create. The route is gated on an approved Verification Status.
request GET "$API_URL/salary-account" -H "Authorization: Bearer $ACCESS_TOKEN"
expect 200 "Salary Account read"
note "status $(jget salary_account.status), number $(jget salary_account.account_number), bank $(jget salary_account.bank_name)"

# ---------------------------------------------------------------------------
# 6. Beneficiary
# ---------------------------------------------------------------------------
step "6. Add a Beneficiary"
# The fake provider only knows bank codes 001 and 002.
request POST "$API_URL/beneficiaries" \
  -H "Authorization: Bearer $ACCESS_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"name":"Chidi Okafor","bank_code":"001","account_number":"0123456789","category":"Family","narration":"Rent"}'
expect 201 "Beneficiary created"
BENEFICIARY_ID="$(jget beneficiary.id)"
note "beneficiary id $BENEFICIARY_ID, resolved name $(jget beneficiary.account_name)"

# ---------------------------------------------------------------------------
# 7. Admin: Salary Pay-in, then the credit
# ---------------------------------------------------------------------------
step "7. Admin login"
request POST "$API_URL/admin/auth/login" \
  -H 'Content-Type: application/json' \
  -d "{\"email\":\"$ADMIN_EMAIL\",\"password\":\"$ADMIN_PASSWORD\"}"
expect 200 "Admin logged in"
ADMIN_TOKEN="$(jget access_token)"
[ -n "$ADMIN_TOKEN" ] || die "Admin login returned no access_token"

step "8. Admin: create a Salary Pay-in"
request POST "$API_URL/admin/pay-ins" \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -H "Idempotency-Key: demo-payin-$RUN_ID" \
  -d "{\"user_id\":\"$USER_ID\",\"amount_minor\":$PAY_IN_MINOR}"
expect 201 "Salary Pay-in created"
# The Pay-in is nested: the id lives at pay_in.id, not at the top level.
PAY_IN_ID="$(jget pay_in.id)"
note "pay_in.id $PAY_IN_ID, status $(jget pay_in.status)"
note "demo bank link $(jget pay_in.demo_bank_url)"

step "9. Admin: simulate the credit"
# This emits the charge.success event a demo bank would send and runs it
# through the real webhook handler, creating the Salary Payment.
SIM_STATUS="$RESP_STATUS"
request POST "$API_URL/admin/pay-ins/$PAY_IN_ID/simulate-credit" \
  -H "Authorization: Bearer $ADMIN_TOKEN"
if [ "$RESP_STATUS" = "409" ]; then
  die "simulate-credit was refused. Start the server with PAYMENT_WEBHOOK_SECRET set and PAYMENT_PROVIDER=fake; the test-only fallback needs an adapter that can sign the event and a configured webhook secret."
fi
expect 202 "Credit simulated"
SALARY_PAYMENT_ID="$(jget salary_payment)"
note "salary payment $SALARY_PAYMENT_ID (test_mode=$(jget test_mode))"

# ---------------------------------------------------------------------------
# 8. Split Rule and Run Now
# ---------------------------------------------------------------------------
# The rule is created after the credit on purpose: crediting a Salary Payment
# runs the automatic Split Execution against whatever active rules exist, and a
# rule fires at most once per payment. Creating the rule afterwards is what
# leaves Run Now something to allocate.
step "10. Create and activate a Split Rule"
request POST "$API_URL/split-rules" \
  -H "Authorization: Bearer $ACCESS_TOKEN" \
  -H 'Content-Type: application/json' \
  -d "{\"name\":\"Rent to Chidi\",\"beneficiary_id\":\"$BENEFICIARY_ID\",\"fixed_minor\":$RULE_FIXED_MINOR,\"priority\":1}"
expect 201 "Split Rule created"
RULE_ID="$(jget split_rule.id)"
note "rule id $RULE_ID, status $(jget split_rule.status)"

request POST "$API_URL/split-rules/$RULE_ID/activate" \
  -H "Authorization: Bearer $ACCESS_TOKEN"
expect 200 "Split Rule activated"
note "status $(jget split_rule.status)"

step "11. Run Now split execution"
request POST "$API_URL/splits/run-now" \
  -H "Authorization: Bearer $ACCESS_TOKEN" \
  -H 'Content-Type: application/json' \
  -H "Idempotency-Key: demo-runnow-$RUN_ID" \
  -d '{}'
expect 201 "Split executed"
note "execution $(jget execution.id), status $(jget execution.status)"
ALLOC_COUNT="$(jget execution.allocations | python3 -c 'import json,sys; print(len(json.load(sys.stdin)))')"
note "allocations: $ALLOC_COUNT"
for index in $(seq 0 $((ALLOC_COUNT - 1))); do
  note "  [$index] $(jget execution.allocations.$index.rule_name): $(jget execution.allocations.$index.destination_type) -> $(jget execution.allocations.$index.allocated_amount_minor) minor ($(jget execution.allocations.$index.status))"
done

# ---------------------------------------------------------------------------
# 9. The beneficiary Transfer the execution created
# ---------------------------------------------------------------------------
# There is no POST /transfers: a Beneficiary Allocation hands its money to the
# transfer path itself. A Wallet Allocation has no transfer, so this reads the
# first allocation that produced one.
step "12. Beneficiary Transfer"
TRANSFER_ID=""
for index in $(seq 0 $((ALLOC_COUNT - 1))); do
  candidate="$(jget_or execution.allocations.$index.transfer_id)"
  if [ -n "$candidate" ]; then
    TRANSFER_ID="$candidate"
    break
  fi
done
[ -n "$TRANSFER_ID" ] || die "The split execution produced no Transfer for a Beneficiary"

request GET "$API_URL/transfers/$TRANSFER_ID" -H "Authorization: Bearer $ACCESS_TOKEN"
expect 200 "Transfer read"
note "transfer id $TRANSFER_ID"
note "amount $(jget transfer.amount_minor) $(jget transfer.currency)"
note "provider reference $(jget transfer.provider_reference)"

# A manual Run Now leaves the Transfer pending: it settles when the background
# reconciliation worker looks the reference up with the provider, so poll rather
# than reading it once.
TRANSFER_STATUS="pending"
deadline=$(( $(date +%s) + TRANSFER_TIMEOUT ))
while [ "$TRANSFER_STATUS" = "pending" ] || [ "$TRANSFER_STATUS" = "processing" ] || [ "$TRANSFER_STATUS" = "retrying" ]; do
  if [ "$(date +%s)" -ge "$deadline" ]; then
    break
  fi
  sleep 3
  request GET "$API_URL/transfers/$TRANSFER_ID" -H "Authorization: Bearer $ACCESS_TOKEN" \
    || die "Lost the Transfer while waiting for it to settle"
  TRANSFER_STATUS="$(jget transfer.status)"
done
if [ "$TRANSFER_STATUS" = "success" ]; then
  ok "Transfer settled (status $TRANSFER_STATUS)"
else
  warn "Transfer did not settle within ${TRANSFER_TIMEOUT}s (status $TRANSFER_STATUS)"
fi

# ---------------------------------------------------------------------------
# 10. Transaction history and receipt
# ---------------------------------------------------------------------------
step "13. Transaction history"
request GET "$API_URL/transactions" -H "Authorization: Bearer $ACCESS_TOKEN"
expect 200 "Transactions listed"
TX_COUNT="$(jget transactions | python3 -c 'import json,sys; print(len(json.load(sys.stdin)))')"
note "$TX_COUNT movement(s):"
for index in $(seq 0 $((TX_COUNT - 1))); do
  note "  [$index] $(jget transactions.$index.kind) $(jget transactions.$index.direction) $(jget transactions.$index.amount_minor) minor"
done

step "14. Receipt"
# Prefer the receipt for the Transfer, falling back to the first movement.
RECEIPT_ID="$(printf '%s' "$RESP_BODY" | python3 -c '
import json, sys
transactions = json.loads(sys.stdin.read() or "{}").get("transactions", [])
preferred = [t["id"] for t in transactions if t.get("kind") == "transfer"]
print(preferred[0] if preferred else (transactions[0]["id"] if transactions else ""))
' 2>/dev/null || true)"
[ -n "$RECEIPT_ID" ] || die "No transaction to receipt"

request GET "$API_URL/transactions/$RECEIPT_ID/receipt" -H "Authorization: Bearer $ACCESS_TOKEN"
expect 200 "Receipt fetched for $RECEIPT_ID"
note "$(printf '%s' "$RESP_BODY" | python3 -c 'import json,sys; d=json.load(sys.stdin); print(json.dumps(d, indent=2)[:600])')"

# ---------------------------------------------------------------------------
# Optional: prove the seeded accounts really log in
# ---------------------------------------------------------------------------
if [ "$CHECK_SEED" = "1" ]; then
  step "15. Seeded demo account login"
  # Proves seed.sql really produced working Argon2id hashes rather than a
  # placeholder. Non-fatal: the demo is useful against an unseeded database.
  request POST "$API_URL/auth/login" \
    -H 'Content-Type: application/json' \
    -d '{"email":"ada@paysplit.test","password":"DemoPass12345"}'
  if [ "$RESP_STATUS" = "200" ]; then
    ok "Seeded account ada@paysplit.test logged in (HTTP $RESP_STATUS)"
  else
    warn "Seeded account did not log in (HTTP $RESP_STATUS). Apply the seed data with: psql \"\$DATABASE_URL\" -f seed.sql"
  fi
fi

# ---------------------------------------------------------------------------
step "Demo complete"
cat <<EOF

Endpoints exercised:
  GET  $BASE_URL/healthz                          server readiness
  POST $API_URL/auth/register                     register a User
  POST $API_URL/auth/verify-email                 confirm the email address
  POST $API_URL/auth/login                        obtain an access token
  POST $API_URL/kyc/start                         BVN verification
  GET  $API_URL/kyc/status                        verification status
  GET  $API_URL/salary-account                    provisioned Salary Account
  POST $API_URL/beneficiaries                     add a Beneficiary
  POST $API_URL/admin/auth/login                  admin session
  POST $API_URL/admin/pay-ins                     Salary Pay-in (keyed)
  POST $API_URL/admin/pay-ins/{id}/simulate-credit test-mode credit
  POST $API_URL/split-rules                       Split Rule
  POST $API_URL/split-rules/{id}/activate         activate the rule
  POST $API_URL/splits/run-now                    Run Now (keyed)
  GET  $API_URL/transfers/{id}                    beneficiary Transfer
  GET  $API_URL/transactions                      transaction history
  GET  $API_URL/transactions/{id}/receipt         receipt

OpenAPI spec: $BASE_URL/openapi.yaml
Swagger UI:   $BASE_URL/docs
EOF