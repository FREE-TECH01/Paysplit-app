package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
)

// PaystackSignatureHeader is the header Paystack publishes the HMAC-SHA512 of
// the callback body on.
const PaystackSignatureHeader = "x-paystack-signature"

// DefaultPaystackBaseURL is the Paystack API the v1 adapter talks to. Test-mode
// keys work against the same host; there is no separate sandbox host.
const DefaultPaystackBaseURL = "https://api.paystack.co"

// Paystack is the payment adapter (spec sections 6, 7, and 10): dedicated
// virtual accounts, the bank list and account resolution, and Transfers, with
// every callback verified against the HMAC-SHA512 Paystack publishes.
type Paystack struct {
	secretKey     string
	baseURL       string
	webhookSecret string
	client        *http.Client
}

// NewPaystack builds the adapter against the Paystack API unless baseURL names
// another endpoint. An empty webhookSecret refuses every callback.
func NewPaystack(secretKey, baseURL, webhookSecret string) *Paystack {
	if baseURL == "" {
		baseURL = DefaultPaystackBaseURL
	}
	return &Paystack{
		secretKey:     secretKey,
		baseURL:       baseURL,
		webhookSecret: webhookSecret,
		client:        &http.Client{Timeout: 20 * time.Second},
	}
}

// paystackEnvelope is the shape every Paystack answer carries: a status flag,
// a message, and the payload.
type paystackEnvelope struct {
	Status  bool            `json:"status"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

// paystackBank is one entry of the bank list.
type paystackBank struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// paystackResolvedAccount is the answer to a bank resolution.
type paystackResolvedAccount struct {
	AccountName string `json:"account_name"`
}

// paystackDedicatedAccount is the answer to a Salary Account assignment.
type paystackDedicatedAccount struct {
	AccountNumber string `json:"account_number"`
	AccountName   string `json:"account_name"`
	Bank          string `json:"bank"`
}

// paystackTransfer is the answer to a transfer initiation or lookup.
type paystackTransfer struct {
	TransferCode string `json:"transfer_code"`
	Reference    string `json:"reference"`
	Status       string `json:"status"`
	Reason       string `json:"reason"`
}

// paystackRecipient is the answer to a recipient creation.
type paystackRecipient struct {
	Code string `json:"code"`
}

// ProvisionSalaryAccount assigns the User a dedicated virtual account. The
// preferred bank is the caller's choice; "test-bank" is the documented test
// path (spec section 6).
func (p *Paystack) ProvisionSalaryAccount(ctx context.Context, request provider.ProvisionRequest) (provider.SalaryAccount, error) {
	preferredBank := strings.TrimSpace(request.PreferredBank)
	if preferredBank == "" {
		preferredBank = "test-bank"
	}
	payload, err := json.Marshal(map[string]any{
		"customer":       request.Email,
		"preferred_bank": preferredBank,
	})
	if err != nil {
		return provider.SalaryAccount{}, fmt.Errorf("providers: encode dedicated account request: %w", err)
	}

	var envelope paystackEnvelope
	if _, err := p.call(ctx, http.MethodPost, "/dedicated_account", payload, &envelope); err != nil {
		return provider.SalaryAccount{}, err
	}
	var account paystackDedicatedAccount
	if err := json.Unmarshal(envelope.Data, &account); err != nil {
		return provider.SalaryAccount{}, fmt.Errorf("providers: decode dedicated account: %w", err)
	}
	if account.AccountNumber == "" {
		return provider.SalaryAccount{}, errors.New("providers: paystack assigned no account number")
	}
	return provider.SalaryAccount{
		ProviderReference: account.AccountNumber,
		AccountNumber:     account.AccountNumber,
		AccountName:       account.AccountName,
		BankName:          account.Bank,
		Status:            provider.SalaryAccountActive,
	}, nil
}

// ListBanks returns the provider's bank list, which is what bank codes on a
// Beneficiary are validated against.
func (p *Paystack) ListBanks(ctx context.Context) ([]provider.Bank, error) {
	var envelope paystackEnvelope
	if _, err := p.call(ctx, http.MethodGet, "/bank", nil, &envelope); err != nil {
		return nil, err
	}
	var banks []paystackBank
	if err := json.Unmarshal(envelope.Data, &banks); err != nil {
		return nil, fmt.Errorf("providers: decode bank list: %w", err)
	}
	list := make([]provider.Bank, 0, len(banks))
	for _, bank := range banks {
		list = append(list, provider.Bank{Code: bank.Code, Name: bank.Name})
	}
	return list, nil
}

// ResolveAccount confirms the account name a bank holds for an account number.
func (p *Paystack) ResolveAccount(ctx context.Context, request provider.ResolveAccountRequest) (provider.ResolvedAccount, error) {
	query := url.Values{}
	query.Set("account_number", request.AccountNumber)
	query.Set("bank_code", request.BankCode)

	var envelope paystackEnvelope
	if _, err := p.call(ctx, http.MethodGet, "/bank/resolve?"+query.Encode(), nil, &envelope); err != nil {
		return provider.ResolvedAccount{}, err
	}
	var resolved paystackResolvedAccount
	if err := json.Unmarshal(envelope.Data, &resolved); err != nil {
		return provider.ResolvedAccount{}, fmt.Errorf("providers: decode resolved account: %w", err)
	}
	if resolved.AccountName == "" {
		return provider.ResolvedAccount{}, errors.New("providers: paystack resolved no account name")
	}
	return provider.ResolvedAccount{AccountName: resolved.AccountName}, nil
}

// InitiateTransfer pays one Beneficiary. Paystack pays a transfer recipient
// rather than a raw account, so the recipient is created first; the transfer
// itself carries the caller's stable reference, which is the idempotency unit
// across retries.
func (p *Paystack) InitiateTransfer(ctx context.Context, request provider.TransferRequest) (provider.TransferResult, error) {
	recipient, err := p.recipientCode(ctx, request, request.RecipientCode)
	if err != nil {
		return provider.TransferResult{}, err
	}
	payload, err := json.Marshal(map[string]any{
		"recipient": recipient,
		"amount":    request.AmountMinor,
		"currency":  request.Currency,
		"reference": request.Reference,
		"reason":    request.Narration,
	})
	if err != nil {
		return provider.TransferResult{}, fmt.Errorf("providers: encode transfer request: %w", err)
	}

	var envelope paystackEnvelope
	if _, err := p.call(ctx, http.MethodPost, "/transfer", payload, &envelope); err != nil {
		return provider.TransferResult{}, err
	}
	transfer, err := decodeTransfer(envelope.Data)
	if err != nil {
		return provider.TransferResult{}, err
	}
	result := normalizeTransfer(request.Reference, transfer)
	result.RecipientCode = recipient
	return result, nil
}

// LookupTransfer reads the provider's own view of a reference. A reference the
// provider never saw is provider.ErrTransferNotFound, which is how
// Reconciliation tells an attempt that never landed from one still in flight.
func (p *Paystack) LookupTransfer(ctx context.Context, reference string) (provider.TransferResult, error) {
	path := "/transfer/verify/" + url.PathEscape(reference)
	var envelope paystackEnvelope
	status, err := p.call(ctx, http.MethodGet, path, nil, &envelope)
	if status == http.StatusNotFound {
		return provider.TransferResult{}, provider.ErrTransferNotFound
	}
	if err != nil {
		return provider.TransferResult{}, err
	}
	transfer, decodeErr := decodeTransfer(envelope.Data)
	if decodeErr != nil {
		return provider.TransferResult{}, decodeErr
	}
	return normalizeTransfer(reference, transfer), nil
}

// ParseWebhook verifies the HMAC-SHA512 Paystack publishes over the raw body
// and decodes the event. An unverified callback is refused before its body is
// trusted, so a forged event can never move money.
func (p *Paystack) ParseWebhook(_ context.Context, headers http.Header, body []byte) (provider.PaymentEvent, error) {
	if !matchesSignature(paystackDigest(p.webhookSecret, body), headers.Get(PaystackSignatureHeader)) {
		return provider.PaymentEvent{}, provider.ErrInvalidWebhookSignature
	}

	var payload paystackWebhook
	if err := json.Unmarshal(body, &payload); err != nil {
		return provider.PaymentEvent{}, fmt.Errorf("providers: decode paystack webhook: %w", err)
	}
	return payload.event()
}

// paystackWebhook is the recorded shape of a Paystack callback.
type paystackWebhook struct {
	Event     string          `json:"event"`
	CreatedAt int64           `json:"createdAt"`
	Data      json.RawMessage `json:"data"`
}

// paystackWebhookData is the event payload. Paystack names the credited
// account differently depending on how the money arrived, so every shape it is
// known to use is read.
type paystackWebhookData struct {
	ID           int64                   `json:"id"`
	Reference    string                  `json:"reference"`
	Amount       int64                   `json:"amount"`
	Currency     string                  `json:"currency"`
	PaidAt       string                  `json:"paidAt"`
	CreatedAt    string                  `json:"createdAt"`
	TransferCode string                  `json:"transfer_code"`
	Details      *paystackAccountDetails `json:"details"`
	Recipient    *paystackRecipientEvent `json:"recipient"`
}

type paystackAccountDetails struct {
	AccountNumber string `json:"account_number"`
}

type paystackRecipientEvent struct {
	Details paystackAccountDetails `json:"details"`
}

// event maps a verified callback onto the port. An event the provider cannot
// be identified is refused rather than acknowledged, because an unidentified
// event cannot be deduplicated.
func (w paystackWebhook) event() (provider.PaymentEvent, error) {
	if w.Event == "" {
		return provider.PaymentEvent{}, errors.New("providers: paystack webhook has no event")
	}
	var data paystackWebhookData
	if err := json.Unmarshal(w.Data, &data); err != nil {
		return provider.PaymentEvent{}, fmt.Errorf("providers: decode paystack webhook payload: %w", err)
	}

	reference := firstNonEmpty(data.Reference, data.TransferCode)
	eventID := ""
	if data.ID > 0 {
		eventID = strconv.FormatInt(data.ID, 10)
	}
	if eventID == "" {
		// A callback without an id is still deduplicated on its event and
		// reference, which is the only stable pair it carries.
		eventID = w.Event + ":" + reference
	}
	if reference == "" {
		return provider.PaymentEvent{}, errors.New("providers: paystack webhook has no reference")
	}

	return provider.PaymentEvent{
		EventID:     eventID,
		Type:        w.Event,
		Reference:   reference,
		AmountMinor: data.Amount,
		Currency:    data.Currency,
		Destination: creditDestination(data.Details, data.Recipient),
		OccurredAt:  eventTime(data.PaidAt, data.CreatedAt, w.CreatedAt),
	}, nil
}

// creditDestination is the account a credit landed in. An event with none of
// the known shapes is unattributable, and the salary slice acknowledges it
// rather than guessing whose salary it was.
func creditDestination(charge *paystackAccountDetails, recipient *paystackRecipientEvent) string {
	if charge != nil && charge.AccountNumber != "" {
		return charge.AccountNumber
	}
	if recipient != nil {
		return recipient.Details.AccountNumber
	}
	return ""
}

// eventTime is when the provider recorded the event, newest evidence first.
func eventTime(paidAt, createdAt string, fallbackEpoch int64) time.Time {
	for _, candidate := range []string{paidAt, createdAt} {
		if parsed, err := time.Parse(time.RFC3339, candidate); err == nil {
			return parsed.UTC()
		}
	}
	if fallbackEpoch > 0 {
		return time.Unix(fallbackEpoch, 0).UTC()
	}
	return time.Time{}
}

// recipientCode returns the transfer recipient Paystack pays. When a cached
// code is supplied (from the Beneficiary row) it is reused; otherwise a new
// recipient is created. Paystack keys a recipient on the account and bank, so
// re-creating one per attempt would file a second provider record for the same
// Beneficiary.
func (p *Paystack) recipientCode(ctx context.Context, request provider.TransferRequest, cachedCode string) (string, error) {
	if cachedCode != "" {
		return cachedCode, nil
	}
	payload, err := json.Marshal(map[string]any{
		"type":           "bank",
		"name":           request.AccountName,
		"account_number": request.AccountNumber,
		"bank_code":      request.BankCode,
	})
	if err != nil {
		return "", fmt.Errorf("providers: encode recipient request: %w", err)
	}
	var envelope paystackEnvelope
	if _, err := p.call(ctx, http.MethodPost, "/beneficiary", payload, &envelope); err != nil {
		return "", err
	}
	var recipient paystackRecipient
	if err := json.Unmarshal(envelope.Data, &recipient); err != nil {
		return "", fmt.Errorf("providers: decode recipient: %w", err)
	}
	if recipient.Code == "" {
		return "", errors.New("providers: paystack returned no recipient code")
	}
	return recipient.Code, nil
}

func decodeTransfer(data json.RawMessage) (paystackTransfer, error) {
	var transfer paystackTransfer
	if err := json.Unmarshal(data, &transfer); err != nil {
		return paystackTransfer{}, fmt.Errorf("providers: decode transfer: %w", err)
	}
	return transfer, nil
}

// normalizeTransfer maps a Paystack transfer status onto the port. Paystack
// reports "ongoing" while the bank is working on it and "abandoned" when the
// payer walked away; neither is a PaySplit transfer state of its own.
func normalizeTransfer(fallbackReference string, transfer paystackTransfer) provider.TransferResult {
	reference := firstNonEmpty(transfer.Reference, transfer.TransferCode, fallbackReference)
	result := provider.TransferResult{Reference: reference}
	switch strings.ToLower(strings.TrimSpace(transfer.Status)) {
	case "success":
		result.Status = provider.TransferSuccess
	case "failed":
		result.Status = provider.TransferFailed
		result.FailureReason = firstNonEmpty(transfer.Reason, "transfer_failed")
	case "reversed":
		result.Status = provider.TransferFailed
		result.FailureReason = "transfer_reversed"
	case "abandoned":
		result.Status = provider.TransferFailed
		result.FailureReason = "transfer_abandoned"
	case "otp", "receiver_transfer":
		result.Status = provider.TransferProcessing
	default:
		result.Status = provider.TransferPending
	}
	return result
}

// call performs one authenticated provider request and decodes the envelope a
// successful answer carries. It returns the HTTP status so a caller can read a
// 404 as "the provider has no record" rather than as a failure. The payload is
// left raw in the envelope: each endpoint reads it into its own shape.
func (p *Paystack) call(ctx context.Context, method, path string, payload []byte, out *paystackEnvelope) (int, error) {
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.baseURL+path, body)
	if err != nil {
		return 0, fmt.Errorf("providers: build paystack request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+p.secretKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := p.client.Do(req)
	if err != nil {
		// A deadline is checked before the context's own state: both look
		// cancelled from here, but only a deadline means the provider may
		// have paid and the attempt is uncertain.
		if errors.Is(err, context.DeadlineExceeded) {
			return 0, fmt.Errorf("%w: %w: paystack did not answer in time",
				provider.ErrProviderUnavailable, provider.ErrProviderTimeout)
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return 0, fmt.Errorf("%w: %w", provider.ErrProviderUnavailable, ctxErr)
		}
		return 0, fmt.Errorf("%w: reach paystack: %v", provider.ErrProviderUnavailable, err)
	}
	defer drain(resp.Body)

	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
	if resp.StatusCode >= 500 {
		return resp.StatusCode, fmt.Errorf("%w: %w: paystack returned %d",
			provider.ErrProviderUnavailable, provider.ErrProviderServerError, resp.StatusCode)
	}
	if readErr != nil {
		return resp.StatusCode, fmt.Errorf("providers: read paystack response: %w", readErr)
	}
	if resp.StatusCode >= 400 {
		// A refusal body can carry account details, so only the status is
		// surfaced.
		return resp.StatusCode, fmt.Errorf("providers: paystack rejected the request: %d", resp.StatusCode)
	}

	var envelope paystackEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return resp.StatusCode, fmt.Errorf("providers: decode paystack response: %w", err)
	}
	if !envelope.Status {
		return resp.StatusCode, fmt.Errorf("providers: paystack refused the request: %s", envelope.Message)
	}
	*out = envelope
	return resp.StatusCode, nil
}
