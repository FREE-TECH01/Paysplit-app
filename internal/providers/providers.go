// Package providers selects concrete adapters for the provider ports at process
// startup. Application code receives the port interfaces, never the adapters.
package providers

import (
	"fmt"

	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider/fake"
)

// Adapters is the provider adapters selected for one running process.
type Adapters struct {
	Verification provider.VerificationProvider
	Payment      provider.PaymentProvider
	Email        provider.EmailProvider
}

// Options names the adapters to select.
type Options struct {
	Verification string
	Payment      string
	// VerificationWebhookSecret enables signature checking on verification
	// callbacks. An empty secret leaves the callback endpoint unregistered, so
	// it can never accept an unsigned event.
	VerificationWebhookSecret string
	PaymentWebhookSecret      string
	// Email names the transactional email adapter (spec §13); ResendAPIKey
	// and EmailFrom configure the Resend adapter.
	Email        string
	ResendAPIKey string
	EmailFrom    string
}

// New selects the named adapters. Real sandbox adapters are added as their
// slices land; the fake adapters are the deterministic default for tests.
func New(options Options) (Adapters, error) {
	verification, err := newVerification(options.Verification, options.VerificationWebhookSecret)
	if err != nil {
		return Adapters{}, err
	}
	payment, err := newPayment(options.Payment, options.PaymentWebhookSecret)
	if err != nil {
		return Adapters{}, err
	}
	email, err := newEmail(options)
	if err != nil {
		return Adapters{}, err
	}
	return Adapters{Verification: verification, Payment: payment, Email: email}, nil
}

func newEmail(options Options) (provider.EmailProvider, error) {
	switch options.Email {
	case "fake":
		return fake.NewEmail(), nil
	case "resend":
		if options.ResendAPIKey == "" {
			return nil, fmt.Errorf("providers: the resend adapter needs RESEND_API_KEY")
		}
		if options.EmailFrom == "" {
			return nil, fmt.Errorf("providers: the resend adapter needs EMAIL_FROM")
		}
		return NewResend(options.ResendAPIKey, options.EmailFrom), nil
	default:
		return nil, fmt.Errorf("providers: unknown email adapter %q", options.Email)
	}
}

func newVerification(name, webhookSecret string) (provider.VerificationProvider, error) {
	switch name {
	case "fake":
		verification := fake.NewVerification()
		if webhookSecret != "" {
			verification.SetWebhookSecret(webhookSecret)
		}
		return verification, nil
	case "dojah":
		return nil, fmt.Errorf("providers: verification adapter %q is not implemented yet", name)
	default:
		return nil, fmt.Errorf("providers: unknown verification adapter %q", name)
	}
}

func newPayment(name, webhookSecret string) (provider.PaymentProvider, error) {
	switch name {
	case "fake":
		payment := fake.NewPayment()
		if webhookSecret != "" {
			payment.SetWebhookSecret(webhookSecret)
		}
		return payment, nil
	case "paystack":
		return nil, fmt.Errorf("providers: payment adapter %q is not implemented yet", name)
	default:
		return nil, fmt.Errorf("providers: unknown payment adapter %q", name)
	}
}
