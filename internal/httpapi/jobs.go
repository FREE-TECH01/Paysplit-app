package httpapi

import (
	"crypto/subtle"
	"net/http"
	"time"
)

// InternalCredentialHeader is an alternative to the bearer token for the
// cron wake-up endpoint.
const InternalCredentialHeader = "X-Internal-Credential"

// handleInternalTick wakes the background worker (spec §15). It requires the
// internal credential and is idempotent: scheduling is deduplicated by window
// and claims are exclusive, so repeated calls run each unit of work once.
func (a *api) handleInternalTick(w http.ResponseWriter, r *http.Request) {
	if !a.internalAuthorized(r) {
		WriteError(w, r, a.logger, Unauthorized("A valid internal credential is required."))
		return
	}
	if a.jobs == nil {
		WriteError(w, r, a.logger, ServiceUnavailable("The background worker is not available.", nil))
		return
	}

	summary, err := a.jobs.Tick(r.Context(), time.Now().UTC())
	if err != nil {
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"status":    "ok",
		"leader":    summary.Leader,
		"scheduled": summary.Scheduled,
		"claimed":   summary.Claimed,
		"succeeded": summary.Succeeded,
		"failed":    summary.Failed,
		"dead":      summary.Dead,
	})
}

// internalAuthorized compares the presented credential in constant time, so a
// wrong guess cannot be narrowed by timing.
func (a *api) internalAuthorized(r *http.Request) bool {
	if a.internalCredential == "" {
		return false
	}
	presented := r.Header.Get(InternalCredentialHeader)
	if presented == "" {
		presented = bearerToken(r)
	}
	if presented == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(presented), []byte(a.internalCredential)) == 1
}
