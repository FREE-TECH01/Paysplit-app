package httpapi_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/notifications"
)

// seedNotification writes one in-app notification row for the user through
// the outbox package and returns its ID.
func seedNotification(t *testing.T, s *salaryServer, userID, eventKey string) string {
	t.Helper()
	tx, err := s.pool.Begin(t.Context())
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if err := notifications.Enqueue(t.Context(), tx, notifications.EnqueueInput{
		EventKey: eventKey,
		UserID:   userID,
		Title:    "A business event",
		Body:     "Something happened.",
	}); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatalf("commit: %v", err)
	}
	var notificationID string
	if err := s.pool.QueryRow(t.Context(),
		`SELECT id FROM notifications WHERE user_id = $1 AND event_key = $2 AND channel = 'in_app'`,
		userID, eventKey).Scan(&notificationID); err != nil {
		t.Fatalf("notification id: %v", err)
	}
	return notificationID
}

// TestNotificationEndpoints covers the ticket bullet: GET /notifications lists
// the User's in-app notifications, POST /notifications/{id}/read marks one
// read, and neither works for another User's rows.
func TestNotificationEndpoints(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")
	userID := userIDForEmail(t, s, "ada@example.com")
	s.verifiedKYCAccess(t, "ben@example.com")
	otherID := userIDForEmail(t, s, "ben@example.com")

	notificationID := seedNotification(t, s, userID, notifications.EventSecurityAlert)
	seedNotification(t, s, userID, notifications.EventSplitCompleted)
	benNotificationID := seedNotification(t, s, otherID, notifications.EventSecurityAlert)

	status, body := s.get(t, "/api/v1/notifications", access)
	if status != http.StatusOK {
		t.Fatalf("list status = %d; body = %s", status, body)
	}
	var payload struct {
		Notifications []map[string]any `json:"notifications"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	// The list carries the caller's in-app rows only — including the
	// new-login alert the auth flow itself wrote — and never another User's.
	seen := map[string]bool{}
	for _, n := range payload.Notifications {
		seen[n["id"].(string)] = true
	}
	if !seen[notificationID] {
		t.Fatalf("list missing the seeded notification; body = %s", body)
	}
	if seen[benNotificationID] {
		t.Fatalf("list carries another User's notification; body = %s", body)
	}
	baseline := len(payload.Notifications)

	if status, _ = s.post(t, "/api/v1/notifications/"+notificationID+"/read", "", access); status != http.StatusOK {
		t.Errorf("mark read status = %d, want 200", status)
	}
	// Marking again is idempotent, not a 404.
	if status, _ = s.post(t, "/api/v1/notifications/"+notificationID+"/read", "", access); status != http.StatusOK {
		t.Errorf("second mark read status = %d, want 200", status)
	}
	// Another User's notification does not exist for the caller.
	if status, body := s.post(t, "/api/v1/notifications/"+seedNotification(t, s, otherID, notifications.EventSplitFailed)+"/read", "", access); status != http.StatusNotFound {
		t.Errorf("other user's notification status = %d; body = %s", status, body)
	}

	// The unread filter drops the read row.
	if status, body = s.get(t, "/api/v1/notifications?unread=true", access); status != http.StatusOK {
		t.Fatalf("unread list status = %d; body = %s", status, body)
	} else if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode unread list: %v", err)
	} else if len(payload.Notifications) != baseline-1 {
		t.Errorf("unread notifications = %d, want %d (the read row dropped)",
			len(payload.Notifications), baseline-1)
	}

	if status, _ = s.get(t, "/api/v1/notifications", ""); status != http.StatusUnauthorized {
		t.Errorf("unauthenticated list status = %d, want 401", status)
	}
}

// TestNotificationPreferencesEndpoints covers the ticket bullet and story 97:
// the preference list reflects the matrix, optional events can be muted, and
// mandatory events and unknown keys are refused.
func TestNotificationPreferencesEndpoints(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")

	status, body := s.get(t, "/api/v1/notification-preferences", access)
	if status != http.StatusOK {
		t.Fatalf("preferences status = %d; body = %s", status, body)
	}
	var payload struct {
		Preferences []struct {
			EventKey  string `json:"event_key"`
			Muted     bool   `json:"muted"`
			Mandatory bool   `json:"mandatory"`
		} `json:"preferences"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode preferences: %v", err)
	}
	if len(payload.Preferences) != len(notifications.Matrix) {
		t.Errorf("preferences = %d, want the full matrix (%d)", len(payload.Preferences), len(notifications.Matrix))
	}

	// Mute an optional event.
	muteBody := `{"event_key":"salary_received","muted":true}`
	if status, body = s.patch(t, "/api/v1/notification-preferences", muteBody, access); status != http.StatusOK {
		t.Fatalf("mute status = %d; body = %s", status, body)
	}
	// The list reflects it.
	if status, body = s.get(t, "/api/v1/notification-preferences", access); status != http.StatusOK {
		t.Fatalf("preferences status = %d", status)
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode preferences: %v", err)
	}
	muted := false
	for _, p := range payload.Preferences {
		if p.EventKey == "salary_received" {
			muted = p.Muted
		}
	}
	if !muted {
		t.Error("salary_received not muted after PATCH")
	}

	// A mandatory notice cannot be muted.
	if status, body = s.patch(t, "/api/v1/notification-preferences", `{"event_key":"transfer_failed","muted":true}`, access); status != http.StatusUnprocessableEntity {
		t.Errorf("mandatory mute status = %d; body = %s", status, body)
	}
	// An unknown event key is refused.
	if status, body = s.patch(t, "/api/v1/notification-preferences", `{"event_key":"not_an_event","muted":true}`, access); status != http.StatusUnprocessableEntity {
		t.Errorf("unknown event status = %d; body = %s", status, body)
	}

	if status, _ = s.get(t, "/api/v1/notification-preferences", ""); status != http.StatusUnauthorized {
		t.Errorf("unauthenticated preferences status = %d, want 401", status)
	}
}

// TestMutedOptionalAlertsStayMuted end-to-end: a muted optional event writes
// no rows, so the feed and the email queue stay clean (story 97).
func TestMutedOptionalAlertsStayMuted(t *testing.T) {
	s := newSalaryServer(t)
	access := s.verifiedKYCAccess(t, "ada@example.com")
	userID := userIDForEmail(t, s, "ada@example.com")

	if status, _ := s.patch(t, "/api/v1/notification-preferences", `{"event_key":"salary_received","muted":true}`, access); status != http.StatusOK {
		t.Fatalf("mute status = %d", status)
	}
	tx, err := s.pool.Begin(t.Context())
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if err := notifications.Enqueue(t.Context(), tx, notifications.EnqueueInput{
		EventKey: notifications.EventSalaryReceived, UserID: userID,
		Title: "Salary received", Body: "Your salary arrived.",
	}); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatalf("commit: %v", err)
	}

	var rows int
	if err := s.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM notifications WHERE user_id = $1 AND event_key = 'salary_received'`,
		userID).Scan(&rows); err != nil {
		t.Fatalf("count: %v", err)
	}
	if rows != 0 {
		t.Errorf("muted event wrote %d rows, want 0", rows)
	}
}
