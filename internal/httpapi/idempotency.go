package httpapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"

	"github.com/go-chi/chi/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/idempotency"
)

// IdempotencyKeyHeader carries the client-generated retry key.
const IdempotencyKeyHeader = "Idempotency-Key"

// IdempotentReplayedHeader marks a response that replayed a stored one.
const IdempotentReplayedHeader = "Idempotent-Replayed"

// validIdempotencyKey is a client-chosen token: UUIDs and opaque strings.
var validIdempotencyKey = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

// requireIdempotencyKey guards a manual money endpoint (spec §11). It must
// mount after a.authenticate: keys are scoped by User and route. A retry with
// the same key and body replays the stored response; the same key with a
// different body conflicts; a request without the header is refused.
func (a *api) requireIdempotencyKey(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authCtx, ok := authFromContext(r.Context())
		if !ok {
			WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
			return
		}

		key := r.Header.Get(IdempotencyKeyHeader)
		if key == "" {
			WriteError(w, r, a.logger, Validation("An "+IdempotencyKeyHeader+" header is required for this action."))
			return
		}
		if !validIdempotencyKey.MatchString(key) {
			WriteError(w, r, a.logger, Validation("The "+IdempotencyKeyHeader+" header must be 1-128 characters of letters, digits, or . _ : -."))
			return
		}

		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			WriteError(w, r, a.logger, Validation("The request body is invalid."))
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))

		claim, err := a.idempotency.Claim(r.Context(), authCtx.user.ID, routeScope(r), key, body)
		if err != nil {
			if errors.Is(err, idempotency.ErrPending) {
				// The action is still running: this is not a poisoned key, so the
				// client gets a retryable 503, not idempotency_conflict.
				WriteError(w, r, a.logger, newAPIError(http.StatusServiceUnavailable, CodeServiceUnavailable,
					"A request with this "+IdempotencyKeyHeader+" is still being processed. Retry shortly.", nil))
				return
			}
			WriteError(w, r, a.logger, Internal(err))
			return
		}

		switch claim.State {
		case idempotency.StateConflict:
			WriteError(w, r, a.logger, IdempotencyConflict(
				"This "+IdempotencyKeyHeader+" was already used with a different request body."))
			return
		case idempotency.StateReplay:
			w.Header().Set(IdempotentReplayedHeader, "true")
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(claim.Response.Status)
			_, _ = w.Write(claim.Response.Body)
			return
		}

		recorder := &responseRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(recorder, r)
		if recorder.status >= http.StatusInternalServerError {
			// A failed action leaves no replay record: the client may retry
			// with the same key and execute again.
			if discardErr := a.idempotency.Discard(context.WithoutCancel(r.Context()), claim.ID); discardErr != nil {
				a.logger.Error("failed to discard idempotency claim", "error_type", fmt.Sprintf("%T", discardErr))
			}
			return
		}
		if completeErr := a.idempotency.Complete(context.WithoutCancel(r.Context()), claim.ID, recorder.status, recorder.body); completeErr != nil {
			// The action already succeeded; losing the replay record only
			// costs replay protection on a retry, so log and move on.
			a.logger.Error("failed to store idempotent response", "error_type", fmt.Sprintf("%T", completeErr))
		}
	})
}

// routeScope names the endpoint a key is scoped to: the method and the
// matched route pattern, so {id} values never fragment a key's scope.
func routeScope(r *http.Request) string {
	if pattern := chi.RouteContext(r.Context()).RoutePattern(); pattern != "" {
		return r.Method + " " + pattern
	}
	return r.Method + " " + r.URL.Path
}

// responseRecorder captures the status and body of a guarded action so the
// response can be replayed to a retry.
type responseRecorder struct {
	http.ResponseWriter
	status int
	body   []byte
}

func (rec *responseRecorder) WriteHeader(status int) {
	rec.status = status
	rec.ResponseWriter.WriteHeader(status)
}

// Write buffers the whole body: a replay must be byte-identical, so a
// truncated capture would corrupt the replayed response. Guarded responses
// are JSON envelopes, so the capture stays small.
func (rec *responseRecorder) Write(chunk []byte) (int, error) {
	rec.body = append(rec.body, chunk...)
	return rec.ResponseWriter.Write(chunk)
}
