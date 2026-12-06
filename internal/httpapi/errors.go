package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
)

// Stable error codes. Clients switch on these, so they must not change.
const (
	CodeValidation          = "validation_error"
	CodeBadRequest          = "bad_request"
	CodeUnauthorized        = "unauthorized"
	CodeForbidden           = "forbidden"
	CodeNotFound            = "not_found"
	CodeMethodNotAllowed    = "method_not_allowed"
	CodeConflict            = "conflict"
	CodeInternal            = "internal_error"
	CodeServiceUnavailable  = "service_unavailable"
	CodeProviderUnavailable = "provider_unavailable"
	CodeRateLimited         = "rate_limited"
	// CodeIdempotencyConflict reports a reused Idempotency-Key with a
	// different request body (spec §11).
	CodeIdempotencyConflict = "idempotency_conflict"
	// CodeDestinationInUse reports a Destination a non-deleted Split Rule still
	// targets (spec §7).
	CodeDestinationInUse = "destination_in_use"
	// CodeInsufficientFunds reports a movement larger than the derived balance.
	CodeInsufficientFunds = "insufficient_funds"
	// CodeOverAllocated reports a Split Rule activation whose active percentage
	// rules would sum above 100% (spec §7).
	CodeOverAllocated = "over_allocated"
	// CodeNoAvailableFunds reports a Run Now against a User with no Remaining
	// Salary and no rule left to allocate (spec §8, story 66).
	CodeNoAvailableFunds = "no_available_funds"
	// CodeRuleExists reports a second non-deleted Split Rule for one
	// Destination (spec §16).
	CodeRuleExists = "rule_exists"
)

// APIError is an error with an HTTP status, a stable code, and a message safe
// to return to clients. The wrapped cause is for logs and is never serialized.
type APIError struct {
	Status  int
	Code    string
	Message string
	Details any

	cause error
}

func (e *APIError) Error() string {
	if e.cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.cause)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// Unwrap exposes the internal cause to errors.Is/As without serializing it.
func (e *APIError) Unwrap() error { return e.cause }

// WithCause attaches an internal cause for logging.
func (e *APIError) WithCause(err error) *APIError {
	e.cause = err
	return e
}

func newAPIError(status int, code, message string, details any) *APIError {
	if details == nil {
		details = map[string]any{}
	}
	return &APIError{Status: status, Code: code, Message: message, Details: details}
}

func NotFound(message string) *APIError {
	return newAPIError(http.StatusNotFound, CodeNotFound, message, nil)
}

func Validation(message string) *APIError {
	return newAPIError(http.StatusUnprocessableEntity, CodeValidation, message, nil)
}

func Unauthorized(message string) *APIError {
	return newAPIError(http.StatusUnauthorized, CodeUnauthorized, message, nil)
}

func Forbidden(message string) *APIError {
	return newAPIError(http.StatusForbidden, CodeForbidden, message, nil)
}

func Conflict(message string) *APIError {
	return newAPIError(http.StatusConflict, CodeConflict, message, nil)
}

func IdempotencyConflict(message string) *APIError {
	return newAPIError(http.StatusConflict, CodeIdempotencyConflict, message, nil)
}

// NoAvailableFunds reports a Run Now with nothing left to allocate (spec §8,
// story 66): the client shows a clear empty state instead of an error.
func NoAvailableFunds(message string) *APIError {
	return newAPIError(http.StatusConflict, CodeNoAvailableFunds, message, nil)
}

func DestinationInUse(message string) *APIError {
	return newAPIError(http.StatusConflict, CodeDestinationInUse, message, nil)
}

func InsufficientFunds(message string) *APIError {
	return newAPIError(http.StatusUnprocessableEntity, CodeInsufficientFunds, message, nil)
}

func OverAllocated(message string) *APIError {
	return newAPIError(http.StatusUnprocessableEntity, CodeOverAllocated, message, nil)
}

func RuleExists(message string) *APIError {
	return newAPIError(http.StatusConflict, CodeRuleExists, message, nil)
}

func RateLimited(message string) *APIError {
	return newAPIError(http.StatusTooManyRequests, CodeRateLimited, message, nil)
}

func BadRequest(message string) *APIError {
	return newAPIError(http.StatusBadRequest, CodeBadRequest, message, nil)
}

func MethodNotAllowed(message string) *APIError {
	return newAPIError(http.StatusMethodNotAllowed, CodeMethodNotAllowed, message, nil)
}

func ServiceUnavailable(message string, checks map[string]any) *APIError {
	return newAPIError(http.StatusServiceUnavailable, CodeServiceUnavailable, message, checks)
}

// ProviderUnavailable reports a provider timeout or 5xx. Service names the
// provider class, for example "verification" or "payment". The action can be
// retried later once the provider recovers.
func ProviderUnavailable(service string) *APIError {
	if service == "" {
		service = "external"
	}
	return newAPIError(http.StatusServiceUnavailable, CodeProviderUnavailable,
		fmt.Sprintf("The %s provider is unavailable. Please try again later.", service),
		map[string]any{"provider": "unavailable"})
}

func Internal(err error) *APIError {
	return newAPIError(http.StatusInternalServerError, CodeInternal,
		"An unexpected error occurred.", nil).WithCause(err)
}

// errorEnvelope is the documented shape of every error response.
type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Details   any    `json:"details"`
	RequestID string `json:"request_id"`
}

// WriteError writes the standard error envelope. Unexpected errors become a
// generic internal_error response; their cause is logged without request data.
func WriteError(w http.ResponseWriter, r *http.Request, logger *slog.Logger, err error) {
	apiErr := Internal(err)
	var typed *APIError
	if errors.As(err, &typed) {
		apiErr = typed
	}

	requestID := RequestIDFromContext(r.Context())
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(apiErr.Status)

	if apiErr.Details == nil {
		apiErr.Details = map[string]any{}
	}

	if apiErr.Status >= http.StatusInternalServerError && logger != nil {
		// Never log the request body, headers, query string, or arbitrary error
		// values: they can contain identity data, account numbers, or tokens.
		logger.Error("request failed",
			"request_id", requestID,
			"code", apiErr.Code,
			"error_type", fmt.Sprintf("%T", err),
		)
	}

	if err := json.NewEncoder(w).Encode(errorEnvelope{Error: errorBody{
		Code:      apiErr.Code,
		Message:   apiErr.Message,
		Details:   apiErr.Details,
		RequestID: requestID,
	}}); err != nil && logger != nil {
		logger.Error("failed to write error response", "request_id", requestID)
	}
}

// WriteJSON writes a JSON response body.
func WriteJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
