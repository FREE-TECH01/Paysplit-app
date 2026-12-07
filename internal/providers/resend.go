package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
)

// Resend is the transactional email adapter (spec §13: Resend for
// transactional email). It posts through the Resend API and maps a timeout or
// 5xx to provider.ErrProviderUnavailable, which is what lets the
// notifications worker treat the send as retryable.
type Resend struct {
	apiKey  string
	from    string
	baseURL string
	client  *http.Client
}

// NewResend builds the adapter against the real Resend API.
func NewResend(apiKey, from string) *Resend {
	return &Resend{
		apiKey:  apiKey,
		from:    from,
		baseURL: "https://api.resend.com",
		client:  &http.Client{Timeout: 10 * time.Second},
	}
}

// resendRequest is the wire shape of one email.
type resendRequest struct {
	From    string   `json:"from"`
	To      []string `json:"to"`
	Subject string   `json:"subject"`
	Text    string   `json:"text"`
}

// SendEmail posts one message. The idempotency key travels as a header, so a
// redelivered send is deduplicated provider-side and can never reach the
// recipient twice.
func (r *Resend) SendEmail(ctx context.Context, message provider.EmailMessage) error {
	payload, err := json.Marshal(resendRequest{
		From:    r.from,
		To:      []string{message.To},
		Subject: message.Subject,
		Text:    message.Body,
	})
	if err != nil {
		return fmt.Errorf("providers: encode email: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.baseURL+"/emails", bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("providers: build email request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+r.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", message.IdempotencyKey)

	resp, err := r.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: send email: %v", provider.ErrProviderUnavailable, err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode >= 500:
		return fmt.Errorf("%w: resend returned %d", provider.ErrProviderUnavailable, resp.StatusCode)
	default:
		return fmt.Errorf("providers: resend rejected the email: %d", resp.StatusCode)
	}
}
