#!/usr/bin/env bash
# demo.sh: 3-5 minute demo of PaySplit API key flows.
# Prerequisites:
#   - PostgreSQL running with migrations applied
#   - DATABASE_URL set (or default used)
#   - ADMIN_EMAIL/ADMIN_PASSWORD set for admin operations
#   - Fake providers are used by default; set real sandbox credentials for live demo
# 
# Run: APP_ENV=development go run ./cmd/api &
#      ./demo.sh
#   or: docker compose up -d && ./demo.sh

set -euo pipefail

BASE_URL="${BASE_URL:-http://localhost:8080}"
# The versioned API contract lives under /api/v1; health and docs sit at the root.
API_URL="${API_URL:-$BASE_URL/api/v1}"
DATABASE_URL="${DATABASE_URL:-postgres://postgres:postgres@localhost:5432/paysplit?sslmode=disable}"

# Colours for output
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m' # No Colour

log() { echo -e "> ${GREEN}$1${NC}"; }
warn() { echo -e "> ${YELLOW}WARNING: $1${NC}"; }
err() { echo -e "> ${RED}ERROR: $1${NC}"; exit 1; }

# Wait for the server to be ready
wait_for_server() {
  local max_attries=30
  for i in $(seq 1 $max_attries); do
    if curl -s -o /dev/null -w "" "$BASE_URL/healthz" 2>/dev/null; then
      log "Server is ready"
      return 0
    fi
    sleep 1
  done
  err "Server did not become ready after $max_attries seconds"
}

# ============================================================
# 1. Register and verify a user
# ============================================================
log "=== Step 1: Register a new user ==="
REGISTER_RESPONSE=$(curl -s -X POST "$API_URL/auth/register" \
  -H "Content-Type: application/json" \
  -d '{"first_name":"Ada","last_name":"Lovelace","email":"ada@paysplit.test","password":"password123","confirm_password":"password123"}')
echo "$REGISTER_RESPONSE" | python3 -m json.tool 2>/dev/null || echo "$REGISTER_RESPONSE"

# Login
LOGIN_RESPONSE=$(curl -s -X POST "$API_URL/auth/login" \
  -H "Content-Type: application/json" \
  -d '{"email":"ada@paysplit.test","password":"password123"}')
ACCESS_TOKEN=$(echo "$LOGIN_RESPONSE" | python3 -c "import sys,json; print(json.load(sys.stdin)['access_token'])" 2>/dev/null || echo "")
if [ -z "$ACCESS_TOKEN" ]; then
  err "Failed to login: $LOGIN_RESPONSE"
fi
log "Logged in, obtained access token"

# ============================================================
# 2. Start KYC verification
# ============================================================
log "=== Step 2: Start KYC verification (BVN) ==="
KYC_START=$(curl -s -X POST "$API_URL/kyc/start" \
  -H "Authorization: Bearer $ACCESS_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"identifier_type":"bvn","identifier":"12345678901","selfie_base64":"dummy_selfie_base64"}')
echo "$KYC_START" | python3 -m json.tool 2>/dev/null || echo "$KYC_START"
KYC_STATUS=$(echo "$KYC_START" | python3 -c "import sys,json; print(json.load(sys.stdin).get('status',''))" 2>/dev/null || echo "")
log "KYC status: $KYC_STATUS"

# Check KYC status
log "=== Step 3: Check KYC status ==="
KYC_CHECK=$(curl -s "$API_URL/kyc/status" -H "Authorization: Bearer $ACCESS_TOKEN")
echo "$KYC_CHECK" | python3 -m json.tool 2>/dev/null || echo "$KYC_CHECK"

# ============================================================
# 4. Provision Salary Account (happens automatically after KYC approval)
# ============================================================
log "=== Step 4: Salary Account provisioning ==="
# The salary account is provisioned automatically after KYC approval in the handler.
# For demo, we'll trigger the provision endpoint directly.
SALARY_RESPONSE=$(curl -s -X GET "$API_URL/salary-account" -H "Authorization: Bearer $ACCESS_TOKEN")
echo "$SALARY_RESPONSE" | python3 -m json.tool 2>/dev/null || echo "$SALARY_RESPONSE"
ACCOUNT_STATUS=$(echo "$SALARY_RESPONSE" | python3 -c "import sys,json; d=json.load(sys.stdin); print(d.get('salary_account',{}).get('status',''))" 2>/dev/null || echo "")
log "Salary Account status: $ACCOUNT_STATUS"

# ============================================================
# 5. Create beneficiaries and split rules (already seeded, but can create via API)
# ============================================================
log "=== Step 5: Create beneficiaries ==="
# beneficiary creation requires KYC approval for restricted actions,
# but we can demonstrate the flow. For now, check existing beneficiaries.
BENEFICIARIES=$(curl -s "$API_URL/beneficiaries" -H "Authorization: Bearer $ACCESS_TOKEN")
echo "$BENEFICIARIES" | python3 -m json.tool 2>/dev/null || echo "$BENEFICIARIES"

# ============================================================
# 6. Run Now split execution
# ============================================================
log "=== Step 6: Run Now split execution ==="
RUN_NOW_RESPONSE=$(curl -s -X POST "$API_URL/splits/run-now" \
  -H "Authorization: Bearer $ACCESS_TOKEN" \
  -H "Idempotency-Key: demo-run-now-001" \
  -d '{}')
echo "$RUN_NOW_RESPONSE" | python3 -m json.tool 2>/dev/null || echo "$RUN_NOW_RESPONSE"

# ============================================================
# 7. List transactions and receipts
# ============================================================
log "=== Step 7: List transactions ==="
TRANSACTIONS=$(curl -s "$API_URL/transactions" -H "Authorization: Bearer $ACCESS_TOKEN")
echo "$TRANSACTIONS" | python3 -m json.tool 2>/dev/null || echo "$TRANSACTIONS"

# Get a receipt for a transaction
if echo "$TRANSACTIONS" | python3 -c "import sys,json; data=json.load(sys.stdin); print(len(data))" 2>/dev/null | grep -q "^[0-9]*$"; then
  FIRST_ID=$(echo "$TRANSACTIONS" | python3 -c "import sys,json; print(json.load(sys.stdin)[0]['id'])" 2>/dev/null || echo "")
  if [ -n "$FIRST_ID" ]; then
    log "=== Step 8: Get receipt for transaction $FIRST_ID ==="
    RECEIPT=$(curl -s "$API_URL/transactions/$FIRST_ID/receipt" -H "Authorization: Bearer $ACCESS_TOKEN")
    echo "$RECEIPT" | python3 -m json.tool 2>/dev/null || echo "$RECEIPT"
  fi
fi

# ============================================================
# 9. Admin: Create Salary Pay-in (if admin credentials provided)
# ============================================================
if [ -n "${ADMIN_EMAIL:-}" ] && [ -n "${ADMIN_PASSWORD:-}" ]; then
  log "=== Step 9: Admin - Create Salary Pay-in ==="
  ADMIN_TOKEN=$(curl -s -X POST "$API_URL/admin/auth/login" \
    -H "Content-Type: application/json" \
    -d "{\"email\":\"$ADMIN_EMAIL\",\"password\":\"$ADMIN_PASSWORD\"}" | python3 -c "import sys,json; print(json.load(sys.stdin)['access_token'])" 2>/dev/null || echo "")

  if [ -n "$ADMIN_TOKEN" ]; then
    PAY_IN_RESPONSE=$(curl -s -X POST "$API_URL/admin/pay-ins" \
      -H "Authorization: Bearer $ADMIN_TOKEN" \
      -H "Idempotency-Key: demo-pay-in-001" \
      -H "Content-Type: application/json" \
      -d '{"user_id":"user_ada","amount_minor":600000}')
    echo "$PAY_IN_RESPONSE" | python3 -m json.tool 2>/dev/null || echo "$PAY_IN_RESPONSE"

    # Simulate credit (test mode fallback)
    log "=== Step 10: Admin - Simulate credit (test mode) ==="
    SIMULATE_RESPONSE=$(curl -s -X POST "$API_URL/admin/pay-ins/$(echo "$PAY_IN_RESPONSE" | python3 -c "import sys,json; print(json.load(sys.stdin)['id'])" 2>/dev/null)/simulate-credit" \
      -H "Authorization: Bearer $ADMIN_TOKEN" \
      -H "Content-Type: application/json" \
      -d '{"test_mode":true}')
    echo "$SIMULATE_RESPONSE" | python3 -m json.tool 2>/dev/null || echo "$SIMULATE_RESPONSE"
  fi
fi

# ============================================================
# 10. Summary
# ============================================================
log "=== Demo complete ==="
echo ""
echo "Key API endpoints demonstrated:"
echo " POST /api/v1/auth/register - Register a new user"
echo " POST /api/v1/auth/login - Login and get JWT token"
echo " POST /api/v1/kyc/start - Start KYC verification"
echo " GET /api/v1/salary-account - Get Salary Account details"
echo " POST /api/v1/splits/run-now - Run Now split execution"
echo " GET /api/v1/transactions - List transaction history"
echo " GET /api/v1/transactions/{id}/receipt - Get receipt"
echo " POST /api/v1/admin/pay-ins - Create Salary Pay-in (admin)"
echo " POST /api/v1/admin/pay-ins/{id}/simulate-credit - Simulate credit (test mode)"
echo ""
echo "OpenAPI spec available at: $BASE_URL/openapi.yaml"
echo "Swagger UI at: $BASE_URL/docs"
