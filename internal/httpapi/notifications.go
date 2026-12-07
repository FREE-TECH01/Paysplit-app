package httpapi

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/notifications"
)

// notificationRoutes mounts the notification endpoints (spec §9 endpoint
// surface): the in-app feed, the read marker, and the preference list.
func (a *api) notificationRoutes(router chi.Router) {
	router.Route("/notifications", func(r chi.Router) {
		r.Use(a.authenticate)
		r.Get("/", a.handleNotificationList)
		r.Post("/{id}/read", a.handleNotificationRead)
	})
	router.With(a.authenticate).Get("/notification-preferences", a.handlePreferenceList)
	router.With(a.authenticate).Patch("/notification-preferences", a.handlePreferenceUpdate)
}

// handleNotificationList pages the User's in-app notifications, newest
// first (story 81 family: the feed is the in-app channel of the matrix).
func (a *api) handleNotificationList(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	q := r.URL.Query()
	unreadOnly := q.Get("unread") == "true"
	limit := 50
	if raw := q.Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 {
			WriteError(w, r, a.logger, Validation("The limit must be a positive number."))
			return
		}
		limit = parsed
	}

	list, err := a.notifications.List(r.Context(), authCtx.user.ID, unreadOnly, limit)
	if err != nil {
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	payloads := make([]map[string]any, 0, len(list))
	for i := range list {
		payloads = append(payloads, notificationPayload(&list[i]))
	}
	WriteJSON(w, http.StatusOK, map[string]any{"notifications": payloads})
}

// handleNotificationRead marks one of the User's notifications read.
func (a *api) handleNotificationRead(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	notification, err := a.notifications.MarkRead(r.Context(), authCtx.user.ID, chi.URLParam(r, "id"))
	if err != nil {
		switch {
		case errors.Is(err, notifications.ErrNotFound):
			WriteError(w, r, a.logger, NotFound("No such notification."))
		default:
			WriteError(w, r, a.logger, Internal(err))
		}
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"notification": notificationPayload(notification)})
}

// handlePreferenceList returns the full event matrix with the User's mute
// state (story 97).
func (a *api) handlePreferenceList(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	preferences, err := a.notifications.Preferences(r.Context(), authCtx.user.ID)
	if err != nil {
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	payloads := make([]map[string]any, 0, len(preferences))
	for _, p := range preferences {
		payloads = append(payloads, map[string]any{
			"event_key": p.EventKey, "muted": p.Muted, "mandatory": p.Mandatory,
		})
	}
	WriteJSON(w, http.StatusOK, map[string]any{"preferences": payloads})
}

type preferenceUpdateRequest struct {
	EventKey string `json:"event_key"`
	Muted    bool   `json:"muted"`
}

// handlePreferenceUpdate mutes or unmutes one optional event. Mandatory
// notices ignore preferences and cannot be muted (story 97).
func (a *api) handlePreferenceUpdate(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	var req preferenceUpdateRequest
	if !decodeBody(w, r, &req) {
		return
	}

	if err := a.notifications.SetPreferenceOwn(r.Context(), authCtx.user.ID, req.EventKey, req.Muted); err != nil {
		switch {
		case errors.Is(err, notifications.ErrUnknownEvent):
			WriteError(w, r, a.logger, Validation("No such notification event."))
		case errors.Is(err, notifications.ErrMandatoryImmutable):
			WriteError(w, r, a.logger, Validation("Mandatory notices always send and cannot be muted."))
		default:
			WriteError(w, r, a.logger, Internal(err))
		}
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"preference": map[string]any{
		"event_key": req.EventKey, "muted": req.Muted,
	}})
}

func notificationPayload(n *notifications.Notification) map[string]any {
	payload := map[string]any{
		"id":         n.ID,
		"type":       n.Type,
		"title":      n.Title,
		"body":       n.Body,
		"event_key":  n.EventKey,
		"class":      n.Class,
		"read":       n.ReadAt != nil,
		"created_at": n.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
	}
	if n.ReadAt != nil {
		payload["read_at"] = n.ReadAt.Format("2006-01-02T15:04:05Z07:00")
	}
	return payload
}
