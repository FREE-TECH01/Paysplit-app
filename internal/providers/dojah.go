package providers

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
)

// DojahSignatureHeader carries the keyed digest PaySplit checks on a Dojah
// callback.
//
// This is a PAYsplit-defined scheme, NOT one Dojah publishes: Dojah documents
// no webhook signature at all, so a real Dojah integration sends nothing here
// and every callback is refused until it is configured to send this header.
// PaySplit defines the check rather than comparing a plaintext shared token,
// which anyone who read one delivery could replay. See README, "Webhook
// secrets".
const DojahSignatureHeader = "X-Dojah-Signature"

// DojahRequestIDHeader is how Dojah names the attempt it just recorded. The
// provider reference is the KYC deduplication unit, so it is read from here
// rather than from any field that could carry identity data.
const DojahRequestIDHeader = "requestid"

// DefaultDojahBaseURL is the Dojah sandbox the v1 adapter is written against.
// Confirmed by the operator: the correct host is sandbox.dojah.io. The value
// previously committed here (sandbox.dohah.com) was a misspelling that would
// have failed every call with a DNS "no such host" error.
const DefaultDojahBaseURL = "https://sandbox.dojah.io"

// Dojah is the identity-verification adapter (spec section 5): a combined
// identity and liveness check on a BVN or NIN, with an asynchronous callback
// for results the synchronous call leaves pending.
//
// The raw identifier and selfie leave in the request and are never retained:
// the adapter returns only the normalized result the KYC slice stores.
type Dojah struct {
	appID         string
	appKey        string
	baseURL       string
	webhookSecret string
	client        *http.Client
}

// NewDojah builds the adapter against the Dojah sandbox unless baseURL names
// another endpoint. An empty webhookSecret leaves ParseWebhook without a key,
// which refuses every callback rather than accepting an unsigned one.
func NewDojah(appID, appKey, baseURL, webhookSecret string) *Dojah {
	if baseURL == "" {
		baseURL = DefaultDojahBaseURL
	}
	return &Dojah{
		appID:         appID,
		appKey:        appKey,
		baseURL:       baseURL,
		webhookSecret: webhookSecret,
		client:        &http.Client{Timeout: 15 * time.Second},
	}
}

// dojahVerificationRequest is the wire shape of one identity check: Dojah
// names the identifier field after the identifier type.
type dojahVerificationRequest struct {
	identifierType string
	Selfie         string `json:"selfie"`
	Value          string `json:"-"`
}

// MarshalJSON writes the identifier under its own type name.
func (r dojahVerificationRequest) MarshalJSON() ([]byte, error) {
	fields := map[string]any{
		r.identifierType: r.Value,
		"selfie":         r.Selfie,
	}
	return json.Marshal(fields)
}

// dojahVerifyResponse is the recorded shape of a Dojah verification answer.
type dojahVerifyResponse struct {
	Code        int    `json:"code"`
	Description string `json:"description"`
	Data        struct {
		Entity struct {
			BVN       string `json:"bvn"`
			NIN       string `json:"nin"`
			FirstName string `json:"first_name"`
			LastName  string `json:"last_name"`
		} `json:"entity"`
		Verification struct {
			Status     string  `json:"status"`
			MatchScore float64 `json:"match_score"`
			Liveness   string  `json:"liveness"`
		} `json:"verification"`
	} `json:"data"`
}

// VerifyIdentity runs one combined identity and selfie check. A timeout or a
// provider 5xx is provider.ErrProviderUnavailable, narrowed to a timeout or a
// server error so the caller can tell an unknown answer from a broken one;
// any other failure is a plain error, which the failure classifier treats as
// terminal instead of retrying forever.
func (d *Dojah) VerifyIdentity(ctx context.Context, request provider.VerificationRequest) (provider.VerificationResult, error) {
	payload, err := json.Marshal(dojahVerificationRequest{
		identifierType: string(request.IdentifierType),
		Selfie:         request.SelfieBase64,
		Value:          request.Identifier,
	})
	if err != nil {
		return provider.VerificationResult{}, fmt.Errorf("providers: encode dojah verification: %w", err)
	}

	url := d.baseURL + "/api/v1/kyc/" + string(request.IdentifierType) + "/verify"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return provider.VerificationResult{}, fmt.Errorf("providers: build dojah request: %w", err)
	}
	req.Header.Set("AppId", d.appID)
	req.Header.Set("Authorization", d.appKey)
	req.Header.Set("Content-Type", "application/json")

	var response dojahVerifyResponse
	status, headers, err := d.do(ctx, req, &response)
	if err != nil {
		return provider.VerificationResult{}, fmt.Errorf("providers: dojah request failed: %w", err)
	}
	if status >= 400 {
		// Surface the exact status and any provider reference header so the
		// operator can see Dojah's response without needing to capture logs.
		ref := getProviderReference(headers)
		return provider.VerificationResult{}, fmt.Errorf("providers: dojah returned status %d; request_id=%s", status, ref)
	}

	result := mapDojahVerification(response)
	ref := headers.Get(DojahRequestIDHeader)
	if ref == "" {
		ref = headers.Get("X-Request-Id")
	}
	if ref == "" {
		ref = headers.Get("request-id")
	}
	if ref == "" {
		var buf [16]byte
		_, _ = rand.Read(buf[:])
		ref = "dojah_" + hex.EncodeToString(buf[:])
	}
	result.ProviderReference = ref
	return result, nil
}

// ParseWebhook verifies the callback signature and decodes the result. An
// unverified callback is refused before its body is trusted, so a forged event
// can never move a Verification Status.
//
// The signature is the PaySplit-defined scheme named by DojahSignatureHeader,
// not one Dojah publishes, so a callback with no signature header is the
// expected outcome of an unconfigured webhook rather than an attack. It is
// refused like any other, and the refusal says so.
func (d *Dojah) ParseWebhook(_ context.Context, headers http.Header, body []byte) (provider.VerificationEvent, error) {
	published := headers.Get(DojahSignatureHeader)
	if published == "" {
		return provider.VerificationEvent{}, fmt.Errorf(
			"providers: dojah callback carries no %s header; that signature scheme is defined by PaySplit, not published by Dojah, so a real Dojah webhook must be configured to send it or every delivery is refused: %w",
			DojahSignatureHeader, provider.ErrInvalidWebhookSignature)
	}
	if !matchesSignature(dojahDigest(d.webhookSecret, body), published) {
		return provider.VerificationEvent{}, fmt.Errorf(
			"providers: dojah callback %s does not match the digest keyed with the configured webhook secret: %w",
			DojahSignatureHeader, provider.ErrInvalidWebhookSignature)
	}

	var payload struct {
		RequestID string `json:"requestid"`
		Status    string `json:"status"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return provider.VerificationEvent{}, fmt.Errorf("providers: decode dojah webhook: %w", err)
	}
	status, ok := mapDojahStatus(payload.Status)
	if !ok {
		return provider.VerificationEvent{}, fmt.Errorf("providers: unknown dojah webhook status %q", payload.Status)
	}
	if payload.RequestID == "" {
		return provider.VerificationEvent{}, errors.New("providers: dojah webhook has no provider reference")
	}
	return provider.VerificationEvent{
		EventID:           payload.RequestID + ":" + payload.Status,
		ProviderReference: payload.RequestID,
		Status:            status,
		Reason:            payload.Reason,
	}, nil
}

// getProviderReference extracts the provider reference (deduplication unit)
// from the Dojah HTTP response headers. Dojah may name this header differently,
// so we try the registered name first, then common alternatives.
func getProviderReference(headers http.Header) string {
	// Registered name first
	if ref := headers.Get(DojahRequestIDHeader); ref != "" {
		return ref
	}
	// Common alternatives Dojah may use
	alternatives := []string{
		"x-request-id",
		"request-id",
		"x-request-id",
		"dojah-request-id",
		"entity-id",
	}
	for _, alt := range alternatives {
		if ref := headers.Get(alt); ref != "" {
			return ref
		}
	}
	return ""
}

// mapDojahVerification is the adapter's mapping onto the port. An entity Dojah
// could resolve means the identity was found; a verdict of invalid is a
// terminal mismatch; anything the provider could not decide is retryable.
// The match threshold is the KYC slice's decision, not the provider's, so a
// found identity is reported approved with its score attached.
func mapDojahVerification(response dojahVerifyResponse) provider.VerificationResult {
	found := response.Data.Entity.FirstName != "" ||
		response.Data.Entity.BVN != "" ||
		response.Data.Entity.NIN != ""
	verdict := response.Data.Verification.Status
	score := normalizeScore(response.Data.Verification.MatchScore)

	result := provider.VerificationResult{
		IdentityFound: found,
		MatchScore:    score,
	}
	switch {
	case !found && response.Code != 0:
		result.Status = provider.VerificationActionRequired
		result.Reason = "identity not found"
	case verdict == "invalid":
		result.Status = provider.VerificationRejected
		result.Reason = firstNonEmpty(response.Description, "identity could not be verified")
	case response.Data.Verification.Liveness == "failed":
		result.Status = provider.VerificationActionRequired
		result.Reason = "liveness check failed"
	case found:
		result.Status = provider.VerificationApproved
	default:
		result.Status = provider.VerificationActionRequired
		result.Reason = firstNonEmpty(response.Description, "the provider could not decide")
	}
	return result
}

func mapDojahStatus(status string) (provider.VerificationStatus, bool) {
	switch status {
	case string(provider.VerificationApproved):
		return provider.VerificationApproved, true
	case string(provider.VerificationActionRequired):
		return provider.VerificationActionRequired, true
	case string(provider.VerificationRejected):
		return provider.VerificationRejected, true
	case string(provider.VerificationPendingReview):
		return provider.VerificationPendingReview, true
	}
	return "", false
}

// do performs the request and decodes a successful body into out. It returns
// the status and the response headers so the caller can decide what the answer
// means without the adapter owning that decision.
func (d *Dojah) do(ctx context.Context, req *http.Request, out any) (int, http.Header, error) {
	resp, err := d.client.Do(req)
	if err != nil {
		// A deadline is checked before the context's own state: both look
		// cancelled from here, but only a deadline means the provider may
		// have answered and the attempt is uncertain.
		if errors.Is(err, context.DeadlineExceeded) {
			return 0, nil, fmt.Errorf("%w: %w: dojah did not answer in time",
				provider.ErrProviderUnavailable, provider.ErrProviderTimeout)
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return 0, nil, fmt.Errorf("%w: %w", provider.ErrProviderUnavailable, ctxErr)
		}
		return 0, nil, fmt.Errorf("%w: reach dojah: %v", provider.ErrProviderUnavailable, err)
	}
	defer drain(resp.Body)

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
		if readErr != nil {
			return resp.StatusCode, resp.Header, fmt.Errorf("providers: read dojah response: %w", readErr)
		}
		if out != nil {
			if decodeErr := json.Unmarshal(body, out); decodeErr != nil {
				return resp.StatusCode, resp.Header, fmt.Errorf("providers: decode dojah response: %w", decodeErr)
			}
		}
		return resp.StatusCode, resp.Header, nil
	case resp.StatusCode >= 500:
		return resp.StatusCode, resp.Header, fmt.Errorf("%w: %w: dojah returned %d",
			provider.ErrProviderUnavailable, provider.ErrProviderServerError, resp.StatusCode)
	default:
		return resp.StatusCode, resp.Header, nil
	}
}

// normalizeScore puts a provider score on the 0-100 scale the port uses. Dojah
// reports a fraction, and a provider that reports whole points must survive.
func normalizeScore(score float64) int {
	if score <= 0 {
		return 0
	}
	if score <= 1 {
		score *= 100
	}
	if score > 100 {
		score = 100
	}
	return int(score + 0.5)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
