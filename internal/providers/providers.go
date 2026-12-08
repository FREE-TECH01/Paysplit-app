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
	// VerificationAppID and VerificationAppKey are the Dojah credentials.
	// VerificationBaseURL and PaymentBaseURL default to the provider sandbox
	// and exist so a test can point an adapter at a recorded endpoint.
	VerificationAppID   string
	VerificationAppKey  string
	VerificationBaseURL string
	// VerificationWebhookSecret enables signature checking on verification
	// callbacks. An empty secret leaves the callback endpoint unregistered, so
	// it can never accept an unsigned event.
	VerificationWebhookSecret string
	PaymentWebhookSecret      string
	PaymentSecretKey          string
	PaymentBaseURL            string
	// Email names the transactional email adapter (spec §13); ResendAPIKey
	// and EmailFrom configure the Resend adapter.
	Email        string
	ResendAPIKey string
	EmailFrom    string
}

// New selects the named adapters. The fake adapters are the deterministic
// default for tests and local development; the real ones are selected by name
// and refuse to come up without their credentials.
func New(options Options) (Adapters, error) {
	verification, err := newVerification(options)
	if err != nil {
		return Adapters{}, err
	}
	payment, err := newPayment(options)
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

func newVerification(options Options) (provider.VerificationProvider, error) {
	switch options.Verification {
	case "fake":
		verification := fake.NewVerification()
		if options.VerificationWebhookSecret != "" {
			verification.SetWebhookSecret(options.VerificationWebhookSecret)
		}
		return verification, nil
	case "dojah":
		if options.VerificationAppID == "" {
			return nil, fmt.Errorf("providers: the dojah adapter needs DOJAH_APP_ID")
		}
		if options.VerificationAppKey == "" {
			return nil, fmt.Errorf("providers: the dojah adapter needs DOJAH_APP_KEY")
		}
		return NewDojah(options.VerificationAppID, options.VerificationAppKey,
			options.VerificationBaseURL, options.VerificationWebhookSecret), nil
	default:
		return nil, fmt.Errorf("providers: unknown verification adapter %q", options.Verification)
	}
}

func newPayment(options Options) (provider.PaymentProvider, error) {
	switch options.Payment {
	case "fake":
		payment := fake.NewPayment()
		if options.PaymentWebhookSecret != "" {
			payment.SetWebhookSecret(options.PaymentWebhookSecret)
		}
		return payment, nil
	case "paystack":
		if options.PaymentSecretKey == "" {
			return nil, fmt.Errorf("providers: the paystack adapter needs PAYSTACK_SECRET_KEY")
		}
		return NewPaystack(options.PaymentSecretKey, options.PaymentBaseURL,
			options.PaymentWebhookSecret), nil
	default:
		return nil, fmt.Errorf("providers: unknown payment adapter %q", options.Payment)
	}
}
