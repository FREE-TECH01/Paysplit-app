package httpapi_test

import (
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/FREE-TECH01/Paysplit-app/internal/notifications"
	"github.com/FREE-TECH01/Paysplit-app/internal/transfers"
)

// assertUTCTimestamp fails unless raw is an RFC 3339 timestamp carrying a UTC
// offset. Spec §16 admits exactly one wire form for every timestamp the API
// emits; a '+hh:mm' offset means the handler rendered a stored moment in the
// process's local zone rather than the platform's, so the same instant reads
// differently per deployment. The check reads the raw string, not a decoded
// value, because the offset is what is under test.
func assertUTCTimestamp(t *testing.T, endpoint, field, raw string) {
	t.Helper()
	if _, err := time.Parse(time.RFC3339, raw); err != nil {
		t.Errorf("%s %s = %q, want an RFC 3339 timestamp", endpoint, field, raw)
		return
	}
	if !strings.HasSuffix(raw, "Z") && !strings.HasSuffix(raw, "+00:00") {
		t.Errorf("%s %s = %q, want the UTC offset Z", endpoint, field, raw)
	}
}

// TestNotificationTimestampsAreUTC covers spec §16 on the in-app feed: the
// created_at and read_at a User reads back are RFC 3339 in UTC, never in the
// zone the API process happens to run in.
func TestNotificationTimestampsAreUTC(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")
	userID := userIDForEmail(t, s, "ada@example.com")
	notificationID := seedNotification(t, s, userID, notifications.EventSecurityAlert)

	status, body := s.get(t, "/api/v1/notifications", access)
	if status != http.StatusOK {
		t.Fatalf("list status = %d; body = %s", status, body)
	}
	var feed struct {
		Notifications []map[string]any `json:"notifications"`
	}
	if err := json.Unmarshal(body, &feed); err != nil {
		t.Fatalf("decode feed: %v", err)
	}
	var created string
	for _, n := range feed.Notifications {
		if n["id"].(string) != notificationID {
			continue
		}
		created, _ = n["created_at"].(string)
	}
	if created == "" {
		t.Fatalf("feed is missing the seeded notification; body = %s", body)
	}
	assertUTCTimestamp(t, "GET /notifications", "created_at", created)

	status, body = s.post(t, "/api/v1/notifications/"+notificationID+"/read", "", access)
	if status != http.StatusOK {
		t.Fatalf("mark read status = %d; body = %s", status, body)
	}
	var marked struct {
		Notification map[string]any `json:"notification"`
	}
	if err := json.Unmarshal(body, &marked); err != nil {
		t.Fatalf("decode marked notification: %v", err)
	}
	readAt, _ := marked.Notification["read_at"].(string)
	if readAt == "" {
		t.Fatalf("marked notification has no read_at; body = %s", body)
	}
	assertUTCTimestamp(t, "POST /notifications/{id}/read", "read_at", readAt)
	assertUTCTimestamp(t, "POST /notifications/{id}/read", "created_at", marked.Notification["created_at"].(string))
}

// TestHistoryTimestampsAreUTC covers spec §16 on the history surface: the
// movement list and detail, the CSV statement's rows, and the statement's own
// boundary in its download filename all read in UTC.
func TestHistoryTimestampsAreUTC(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")
	userID := userIDForEmail(t, s, "ada@example.com")
	salaryEntryID, _ := seedHistory(t, s, userID)

	status, body := s.get(t, "/api/v1/transactions", access)
	if status != http.StatusOK {
		t.Fatalf("list status = %d; body = %s", status, body)
	}
	var page struct {
		Transactions []map[string]any `json:"transactions"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(page.Transactions) == 0 {
		t.Fatalf("list is empty; body = %s", body)
	}
	for _, movement := range page.Transactions {
		assertUTCTimestamp(t, "GET /transactions", "created_at", movement["created_at"].(string))
	}

	status, body = s.get(t, "/api/v1/transactions/"+salaryEntryID, access)
	if status != http.StatusOK {
		t.Fatalf("detail status = %d; body = %s", status, body)
	}
	var detail struct {
		Transaction map[string]any `json:"transaction"`
	}
	if err := json.Unmarshal(body, &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	assertUTCTimestamp(t, "GET /transactions/{id}", "created_at", detail.Transaction["created_at"].(string))

	// The CSV statement names its boundaries in the download filename and
	// stamps every movement row.
	from := url.QueryEscape(time.Now().UTC().Add(-48 * time.Hour).Format(time.RFC3339))
	to := url.QueryEscape(time.Now().UTC().Add(time.Hour).Format(time.RFC3339))
	status, body, headers := doKeyed(t, s, http.MethodGet,
		"/api/v1/statements?from="+from+"&to="+to, "", access, "")
	if status != http.StatusOK {
		t.Fatalf("statement status = %d; body = %s", status, body)
	}
	movements := 0
	for line := range strings.SplitSeq(string(body), "\n") {
		fields, fieldsErr := csv.NewReader(strings.NewReader(line)).Read()
		if fieldsErr != nil || len(fields) < 2 || fields[0] != "movement" {
			continue
		}
		movements++
		assertUTCTimestamp(t, "GET /statements", "occurred_at", fields[1])
	}
	if movements == 0 {
		t.Errorf("statement carries no movement rows; body = %s", body)
	}

	// A boundary given with an offset is named by the UTC day it covers, so a
	// statement's filename never disagrees with the instants inside it.
	offsetFrom := url.QueryEscape("2026-06-01T00:30:00+03:00")
	offsetTo := url.QueryEscape("2026-06-02T00:30:00+03:00")
	status, _, headers = doKeyed(t, s, http.MethodGet,
		"/api/v1/statements?from="+offsetFrom+"&to="+offsetTo, "", access, "")
	if status != http.StatusOK {
		t.Fatalf("offset statement status = %d", status)
	}
	if want := "statement-20260531-20260601.csv"; !strings.Contains(headers.Get("Content-Disposition"), want) {
		t.Errorf("Content-Disposition = %q, want a filename naming %s",
			headers.Get("Content-Disposition"), want)
	}
}

// TestWalletTimestampsAreUTC covers spec §16 on the wallet surface: the
// return's own timestamp, every posting a page lists, and the cursor the page
// ends with all read in UTC.
func TestWalletTimestampsAreUTC(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")

	status, body := s.post(t, "/api/v1/wallets", `{"name":"Rent"}`, access)
	if status != http.StatusCreated {
		t.Fatalf("create status = %d, want 201; body = %s", status, body)
	}
	walletID := walletID(t, body)
	fundViaLedger(t, s, "ada@example.com", walletID, 50000)

	status, body, _ = doKeyed(t, s, http.MethodPost, "/api/v1/wallets/"+walletID+"/return",
		`{"amount_minor":20000}`, access, "key-timestamps-utc")
	if status != http.StatusCreated {
		t.Fatalf("return status = %d, want 201; body = %s", status, body)
	}
	var returned struct {
		WalletReturn map[string]any `json:"wallet_return"`
	}
	if err := json.Unmarshal(body, &returned); err != nil {
		t.Fatalf("decode return: %v", err)
	}
	assertUTCTimestamp(t, "POST /wallets/{id}/return", "created_at", returned.WalletReturn["created_at"].(string))

	status, body = s.get(t, "/api/v1/wallets/"+walletID+"/transactions?limit=1", access)
	if status != http.StatusOK {
		t.Fatalf("transactions status = %d; body = %s", status, body)
	}
	var postings struct {
		Postings   []map[string]any `json:"postings"`
		NextCursor string           `json:"next_cursor"`
	}
	if err := json.Unmarshal(body, &postings); err != nil {
		t.Fatalf("decode postings: %v", err)
	}
	if len(postings.Postings) == 0 {
		t.Fatalf("page is empty; body = %s", body)
	}
	for _, posting := range postings.Postings {
		assertUTCTimestamp(t, "GET /wallets/{id}/transactions", "created_at", posting["created_at"].(string))
	}
	if postings.NextCursor == "" {
		t.Fatalf("page has no next cursor; body = %s", body)
	}

	decoded, err := base64.RawURLEncoding.DecodeString(postings.NextCursor)
	if err != nil {
		t.Fatalf("decode cursor: %v", err)
	}
	var cursor struct {
		CreatedAt string `json:"created_at"`
	}
	if err := json.Unmarshal(decoded, &cursor); err != nil {
		t.Fatalf("decode cursor payload: %v", err)
	}
	assertUTCTimestamp(t, "GET /wallets/{id}/transactions", "cursor created_at", cursor.CreatedAt)
}

// TestTransferTimestampsAreUTC covers spec §16 on the Transfer surface: every
// moment a User reads off their own Transfer -- when it was raised, when the
// provider was asked, when the next attempt is due, and when it settled -- is
// the one wire form the contract admits.
func TestTransferTimestampsAreUTC(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")
	userID := userIDForEmail(t, s, "ada@example.com")
	beneficiaryID := createBeneficiary(t, s, access)
	transferID := seedTransfer(t, s, userID, beneficiaryID, "tr_utc", 250000, transfers.StatusFailed)

	status, body := s.get(t, "/api/v1/transfers/"+transferID, access)
	if status != http.StatusOK {
		t.Fatalf("get transfer status = %d; body = %s", status, body)
	}
	assertEveryTransferTimestamp(t, "GET /transfers/{id}", decodeTransferPayload(t, body))

	// A retry moves the Transfer back through the provider, so the moments it
	// sets on the way are on the record too.
	status, body = s.postKeyed(t, "/api/v1/transfers/"+transferID+"/retry", access, "key-transfer-utc")
	if status != http.StatusAccepted {
		t.Fatalf("retry status = %d, want 202; body = %s", status, body)
	}
	retried := decodeTransferPayload(t, body)
	if retried["status"] != transfers.StatusSuccess && retried["status"] != transfers.StatusPending &&
		retried["status"] != transfers.StatusProcessing {
		t.Errorf("retried transfer status = %v, want a state the retry moves it into; body = %s",
			retried["status"], body)
	}
	assertEveryTransferTimestamp(t, "POST /transfers/{id}/retry", retried)

	// The retry has to have moved at least one of the moments under test, or
	// this test would pass by never looking at a populated field.
	moved := false
	for _, field := range []string{"initiated_at", "next_attempt_at", "settled_at"} {
		if value, ok := retried[field].(string); ok && value != "" {
			moved = true
		}
	}
	if !moved {
		t.Errorf("the retried transfer records no provider moment at all; body = %s", body)
	}
}

// assertEveryTransferTimestamp holds every timestamp the payload emits to the
// one wire form spec §16 admits. A field the Transfer has not reached is null
// and is not a moment, so only the populated ones are checked.
func assertEveryTransferTimestamp(t *testing.T, endpoint string, transfer map[string]any) {
	t.Helper()
	for _, field := range []string{"created_at", "updated_at", "initiated_at", "next_attempt_at", "settled_at"} {
		value, present := transfer[field].(string)
		if !present || value == "" {
			continue
		}
		assertUTCTimestamp(t, endpoint, field, value)
	}
}

// decodeTransferPayload reads the transfer object out of an envelope.
func decodeTransferPayload(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var envelope struct {
		Transfer map[string]any `json:"transfer"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode transfer from %s: %v", body, err)
	}
	if envelope.Transfer == nil {
		t.Fatalf("response carries no transfer; body = %s", body)
	}
	return envelope.Transfer
}
