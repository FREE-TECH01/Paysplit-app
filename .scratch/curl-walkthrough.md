# PaySplit API — curl walkthrough (every endpoint, in order)

Run against a locally started server with the **fake** providers
(`VERIFICATION_PROVIDER=fake`, `PAYMENT_PROVIDER=fake`, `EMAIL_PROVIDER=fake`,
`ALLOW_FAKE_PROVIDERS=true`) so every flow resolves deterministically.

## Setup (once per shell)

```sh
set -a && . ./.env && set +a          # loads DATABASE_URL, ADMIN_*, INTERNAL_CREDENTIAL, ...
BASE=http://localhost:8080
API=$BASE/api/v1
EMAIL="ada.obi@example.com"           # your test User's email — reuse throughout
PASS='Passw0rd1234!'
NEWPASS='Nigerian1Pass!'

# helpers
api()  { local m=$1 p=$2; shift 2; curl -sS -X "$m" "$API$p" \
           -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' "$@"; }
admin(){ local m=$1 p=$2; shift 2; curl -sS -X "$m" "$API$p" \
           -H "Authorization: Bearer $ADMIN_TOKEN" -H 'Content-Type: application/json' "$@"; }
verify_token() {  # the fake email provider writes tokens to the outbox table
  psql "$DATABASE_URL" -tA -c "SELECT payload->>'token' FROM outbox
    WHERE type='email_verification' AND recipient='$EMAIL'
    ORDER BY created_at DESC LIMIT 1";
}
```

---

## 0 · Operations (root, no auth)

```sh
curl -i $BASE/healthz                 # {"status":"ok"}
curl -i $BASE/readyz                  # {"status":"ready"}
curl -i $BASE/docs                    # Swagger UI (HTML)
curl -i $BASE/openapi.yaml            # the spec itself
```

## 1 · Auth lifecycle

```sh
# register
curl -sS -X POST $API/auth/register -H 'Content-Type: application/json' -d '{
  "first_name":"Ada","last_name":"Obi","email":"'"$EMAIL"'",
  "password":"'"$PASS"'","confirm_password":"'"$PASS"'"}'

# resend verification (optional hit)
curl -sS -X POST $API/auth/resend-verification -H 'Content-Type: application/json' \
  -d '{"email":"'"$EMAIL"'"}'

# verify email — token from the outbox (no endpoint returns it)
TOKEN_V=$(verify_token)
curl -sS -X POST $API/auth/verify-email -H 'Content-Type: application/json' \
  -d '{"token":"'"$TOKEN_V"'"}'

# login -> user token
TOKEN=$(curl -sS -X POST $API/auth/login -H 'Content-Type: application/json' \
  -d '{"email":"'"$EMAIL"'","password":"'"$PASS"'"}' | jq -r .access_token)

# refresh
REFRESH=$(curl -sS -X POST $API/auth/login -H 'Content-Type: application/json' \
  -d '{"email":"'"$EMAIL"'","password":"'"$PASS"'"}' | jq -r .refresh_token)
curl -sS -X POST $API/auth/refresh -H 'Content-Type: application/json' \
  -d '{"refresh_token":"'"$REFRESH"'"}'

# forgot -> reset (reset token also lands in the outbox)
curl -sS -X POST $API/auth/forgot-password -H 'Content-Type: application/json' \
  -d '{"email":"'"$EMAIL"'"}'
RESET_TOKEN=$(psql "$DATABASE_URL" -tA -c "SELECT payload->>'token' FROM outbox
  WHERE type='password_reset' AND recipient='$EMAIL'
  ORDER BY created_at DESC LIMIT 1")
curl -sS -X POST $API/auth/reset-password -H 'Content-Type: application/json' \
  -d '{"token":"'"$RESET_TOKEN"'","new_password":"'"$NEWPASS"'"}'

# login with the new password, then change it, then logout
TOKEN=$(curl -sS -X POST $API/auth/login -H 'Content-Type: application/json' \
  -d '{"email":"'"$EMAIL"'","password":"'"$NEWPASS"'"}' | jq -r .access_token)
curl -sS -X POST $API/auth/password -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"current_password":"'"$NEWPASS"'","password":"'"$PASS"'","confirm_password":"'"$PASS"'"}'
TOKEN=$(curl -sS -X POST $API/auth/login -H 'Content-Type: application/json' \
  -d '{"email":"'"$EMAIL"'","password":"'"$PASS"'"}' | jq -r .access_token)
curl -sS -X POST $API/auth/logout -H "Authorization: Bearer $TOKEN"
# re-login afterwards: TOKEN=$(... /auth/login ... | jq -r .access_token)
```

## 2 · Current user

```sh
api GET /me
api PATCH /me -d '{"first_name":"Ada","last_name":"Obi"}'
api POST /me/export -d '{}'
```

## 3 · KYC (fake provider approves any well-formed submission)

```sh
api POST /kyc/start -d '{"identifier_type":"bvn","identifier":"12345678901","selfie_base64":"ZHVtbXktc2VsZmll"}'
api GET  /kyc/status        # in progress or approved
api POST /kyc/verify -d '{"identifier_type":"bvn","identifier":"12345678901","selfie_base64":"ZHVtbXktc2VsZmll"}'
api GET  /kyc/status        # approved
# kyc/retry only answers from a failed Verification Status; hitting it now is
# expected to return a conflict — that IS the sufficient evidence.
api POST /kyc/retry -d '{"identifier_type":"bvn","identifier":"12345678901","selfie_base64":"ZHVtbXktc2VsZmll"}'
```

## 4 · Salary Account

```sh
api POST /salary-account/provision -d '{}'   # fake provider assigns instantly
api GET  /salary-account
api GET  /salary-account/balance
api PATCH /salary-account/expected-date -d '{"day":25}'
```

## 5 · Beneficiaries

```sh
api POST /beneficiaries/lookup -d '{"account_number":"0123456789","bank_code":"057"}'
BEN=$(api POST /beneficiaries -d '{
  "name":"Chidi Okonkwo","category":"savings","bank_code":"057",
  "account_number":"0123456789","narration":"June rent"}' | jq -r .id)
BEN2=$(api POST /beneficiaries -d '{
  "name":"Unused One","category":"savings","bank_code":"057",
  "account_number":"0987654321","narration":"delete me later"}' | jq -r .id)
api GET  /beneficiaries
api GET  /beneficiaries/$BEN
api PATCH /beneficiaries/$BEN -d '{
  "name":"Chidi Okonkwo","category":"savings","bank_code":"057",
  "account_number":"0123456789","narration":"July rent"}'
```

## 6 · Wallets

```sh
WAL=$(api POST /wallets -d '{
  "name":"Rent","category":"housing","target":"Landlord account",
  "description":"Monthly rent reserve"}' | jq -r .id)
api GET  /wallets
api GET  /wallets/$WAL
api PATCH /wallets/$WAL -d '{
  "name":"Rent","category":"housing","target":"Landlord account",
  "description":"Monthly rent reserve (updated)"}'
```

## 7 · Admin + Salary Pay-in (funds the Salary Payment)

```sh
ADMIN_TOKEN=$(curl -sS -X POST $API/admin/auth/login -H 'Content-Type: application/json' \
  -d '{"email":"'"$ADMIN_EMAIL"'","password":"'"$ADMIN_PASSWORD"'"}' | jq -r .access_token)
USR_ID=$(api GET /me | jq -r .id)

admin GET    /me
admin PATCH  /me -d '{"first_name":"Grace","last_name":"Admin"}'
admin POST   /me/password -d '{"current_password":"'"$ADMIN_PASSWORD"'","new_password":"'"$ADMIN_PASSWORD"'"}'
admin GET    /admin/users
admin GET    /admin/users/$USR_ID

PAYIN=$(admin POST /admin/pay-ins -H "Idempotency-Key: walk-$(date +%s)" \
  -d '{"user_id":"'"$USR_ID"'","amount_minor":15000000}' | jq -r .id)
admin GET    /admin/pay-ins
admin GET    /admin/pay-ins/$PAYIN
admin POST   /admin/pay-ins/$PAYIN/simulate-credit -d '{"test_mode":true}'
admin GET    /admin/salary-transactions
```

## 8 · Split Rules (one fixed, one percentage — both to the beneficiary)

```sh
RULE1=$(api POST /split-rules -d '{
  "name":"Rent 40%","destination_type":"beneficiary","destination_id":"'"$BEN"'",
  "method":"percentage","value":40,"priority":1}' | jq -r .id)
RULE2=$(api POST /split-rules -d '{
  "name":"Fees flat","destination_type":"beneficiary","destination_id":"'"$BEN2"'",
  "method":"fixed","value":50000,"priority":2}' | jq -r .id)
api GET   /split-rules
api GET   /split-rules/$RULE1
api PATCH /split-rules/$RULE1 -d '{"name":"Rent 45%","method":"percentage","value":45,"priority":1}'
api POST  /split-rules/$RULE1/activate
api POST  /split-rules/$RULE1/pause
api POST  /split-rules/$RULE1/resume
api POST  /split-rules/$RULE2/activate
```

## 9 · Run Now + history

```sh
api POST /splits/run-now -H "Idempotency-Key: walk-run-$(date +%s)" -d '{}'
api GET  /transactions
TX=$(api GET /transactions | jq -r '.items[0].id')   # newest first; adjust to the list envelope
api GET  /transactions/$TX
api GET  /transactions/$TX/receipt
api GET  /statements
api GET  /wallets/$WAL/transactions
```

## 10 · Transfers

```sh
TR=$(api GET /transactions | jq -r '[.items[] | select(.type=="transfer")][0].id')  # the Transfer the execution created
api GET  /transfers/$TR
# retry only acts on a failed Transfer; a conflict response on a settled one is
# the sufficient evidence.
api POST /transfers/$TR/retry -d '{}'
```

## 11 · Wallet Return

```sh
api POST /wallets/$WAL/return -d '{"amount_minor":2500000}'
api GET  /wallets/$WAL/transactions
```

## 12 · Notifications

```sh
api GET /notifications
NOTIF=$(api GET /notifications | jq -r '.items[0].id')
api POST /notifications/$NOTIF/read -d '{}'
api GET   /notification-preferences
api PATCH /notification-preferences -d '{
  "transfer_completed":true,"transfer_failed":true,"salary_received":false}'
```

## 13 · Deletes (only unused resources — used ones are guard-refused)

```sh
api DELETE /split-rules/$RULE2        # deactivate/pause first if the guard requires it
api DELETE /wallets/$WAL              # only after Wallet Return drained/allowed state
api DELETE /beneficiaries/$BEN2
```

## 14 · Jobs (internal tick)

```sh
curl -sS -X POST $API/internal/tick -H "X-Internal-Credential: $INTERNAL_CREDENTIAL" -d '{}'
```

## 15 · Guard checks (negative evidence)

```sh
curl -sS -o /dev/null -w '%{http_code}\n' $API/me -H "Authorization: Bearer $ADMIN_TOKEN"   # 401/403
curl -sS -o /dev/null -w '%{http_code}\n' $API/admin/users -H "Authorization: Bearer $TOKEN" # 401/403
curl -sS -o /dev/null -w '%{http_code}\n' $API/me                                              # 401
```

## Not reachable by curl (by design)

- `POST /webhooks/paystack`, `POST /webhooks/dojah` — unsigned bodies are
  refused with 401. `simulate-credit` (phase 7) exercises the Paystack webhook
  handler end-to-end server-side; the Dojah handler is covered by
  `go test ./internal/providers` and the sandbox suite.