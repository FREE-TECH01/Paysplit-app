package transfers_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/transfers"
)

// The adapters distinguish three provider answers: a timeout (the provider may
// have taken the money, so the answer is unknown), a 5xx (the provider is up
// but unwell, so the attempt can be repeated), and a refusal (retrying cannot
// help). spec section 10 gives them different consequences, so the Transfer
// must not collapse the first two into one reason and one kind of retry.
func TestTimeoutFailureIsUncertainButAProviderOutOfServiceIsNot(t *testing.T) {
	tests := []struct {
		name          string
		err           error
		wantReason    string
		wantUncertain bool
	}{
		{
			name: "a timeout leaves the attempt unknown",
			err: fmt.Errorf("%w: %w: paystack did not answer in time",
				provider.ErrProviderUnavailable, provider.ErrProviderTimeout),
			wantReason:    transfers.ReasonProviderTimeout,
			wantUncertain: true,
		},
		{
			name: "a 5xx says the call may be repeated",
			err: fmt.Errorf("%w: %w: paystack returned 503",
				provider.ErrProviderUnavailable, provider.ErrProviderServerError),
			wantReason:    transfers.ReasonProviderUnavailable,
			wantUncertain: false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			transfer := f.recordInitiation(t, 250_000)
			f.payment.SetTransferError(test.err)

			retrying, err := f.store.Initiate(context.Background(), transfer.ID)
			if err != nil {
				t.Fatalf("Initiate() error = %v", err)
			}
			if retrying.Status != transfers.StatusRetrying {
				t.Fatalf("status = %q, want %q", retrying.Status, transfers.StatusRetrying)
			}
			if retrying.FailureReason != test.wantReason {
				t.Errorf("failure reason = %q, want %q", retrying.FailureReason, test.wantReason)
			}
			if retrying.Uncertain != test.wantUncertain {
				t.Errorf("uncertain = %v, want %v", retrying.Uncertain, test.wantUncertain)
			}
		})
	}
}
