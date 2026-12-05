package salary_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/auth"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider/fake"
	"github.com/FREE-TECH01/Paysplit-app/internal/salary"
	"github.com/FREE-TECH01/Paysplit-app/internal/testutil"
)

func newUser(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()
	pool, _ := testutil.Postgres(t)
	authStore := auth.NewStore(pool)
	if _, _, err := authStore.Register(t.Context(), "Ada", "Lovelace", "ada@example.com", "correct-horse-12"); err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	var userID string
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users WHERE email='ada@example.com'`).Scan(&userID); err != nil {
		t.Fatalf("find user: %v", err)
	}
	return pool, userID
}

func TestProvisionCreatesSalaryAccountOnce(t *testing.T) {
	pool, userID := newUser(t)
	ctx := context.Background()
	payment := fake.NewPayment()
	store := salary.NewStore(pool)

	account, err := store.Provision(ctx, payment, userID, "ada@example.com")
	if err != nil {
		t.Fatalf("Provision() error = %v", err)
	}
	if account.Status != string(provider.SalaryAccountActive) {
		t.Errorf("status = %q, want active", account.Status)
	}
	if account.AccountNumber == "" || account.AccountName == "" || account.BankName == "" {
		t.Errorf("account = %+v, want number, name, and bank", account)
	}

	// A second call reuses the account instead of provisioning another.
	again, err := store.Provision(ctx, payment, userID, "ada@example.com")
	if err != nil {
		t.Fatalf("repeat Provision() error = %v", err)
	}
	if again.ProviderReference != account.ProviderReference {
		t.Errorf("provider reference = %q, want %q", again.ProviderReference, account.ProviderReference)
	}
	if again.AccountNumber != account.AccountNumber {
		t.Errorf("account number = %q, want %q", again.AccountNumber, account.AccountNumber)
	}
	if payment.ProvisionCalls() != 1 {
		t.Errorf("provider calls = %d, want 1", payment.ProvisionCalls())
	}
}

func TestProvisioningFailureIsRecordedAndRetryable(t *testing.T) {
	pool, userID := newUser(t)
	ctx := context.Background()
	payment := fake.NewPayment()
	store := salary.NewStore(pool)

	payment.SetProvisionError(provider.ErrProviderUnavailable)
	if _, err := store.Provision(ctx, payment, userID, "ada@example.com"); err == nil {
		t.Fatal("Provision() = nil error, want provider failure")
	}

	// The failed attempt is recorded, so the user can see and retry it.
	account, err := store.Get(ctx, userID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if account.Status != string(provider.SalaryAccountFailed) {
		t.Errorf("status = %q, want failed", account.Status)
	}
	if account.FailureReason == "" {
		t.Error("failure reason is empty, want an explanation")
	}

	// A retry after the provider recovers moves the account to active.
	payment.SetProvisionError(nil)
	account, err = store.Retry(ctx, payment, userID, "ada@example.com")
	if err != nil {
		t.Fatalf("Retry() error = %v", err)
	}
	if account.Status != string(provider.SalaryAccountActive) {
		t.Errorf("status after retry = %q, want active", account.Status)
	}
	if account.FailureReason != "" {
		t.Errorf("failure reason = %q, want cleared after success", account.FailureReason)
	}
}

func TestRetryIsRejectedWhenAlreadyActive(t *testing.T) {
	pool, userID := newUser(t)
	ctx := context.Background()
	payment := fake.NewPayment()
	store := salary.NewStore(pool)

	if _, err := store.Provision(ctx, payment, userID, "ada@example.com"); err != nil {
		t.Fatalf("Provision() error = %v", err)
	}
	if _, err := store.Retry(ctx, payment, userID, "ada@example.com"); !errors.Is(err, salary.ErrActive) {
		t.Errorf("Retry() error = %v, want ErrActive", err)
	}
	if payment.ProvisionCalls() != 1 {
		t.Errorf("provider calls = %d, want 1 (a rejected retry must not call the provider)", payment.ProvisionCalls())
	}
}

func TestExpectedSalaryDayIsValidatedAndStored(t *testing.T) {
	pool, userID := newUser(t)
	ctx := context.Background()
	payment := fake.NewPayment()
	store := salary.NewStore(pool)

	if _, err := store.Provision(ctx, payment, userID, "ada@example.com"); err != nil {
		t.Fatalf("Provision() error = %v", err)
	}

	for _, day := range []int{0, 32, -1, 300} {
		if _, err := store.SetExpectedSalaryDay(ctx, userID, day); !salary.IsValidation(err) {
			t.Errorf("day %d error = %v, want validation error", day, err)
		}
	}

	account, err := store.SetExpectedSalaryDay(ctx, userID, 27)
	if err != nil {
		t.Fatalf("SetExpectedSalaryDay() error = %v", err)
	}
	if account.ExpectedSalaryDay == nil || *account.ExpectedSalaryDay != 27 {
		t.Errorf("expected salary day = %v, want 27", account.ExpectedSalaryDay)
	}

	// The stored day survives a later read.
	reread, err := store.Get(ctx, userID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if reread.ExpectedSalaryDay == nil || *reread.ExpectedSalaryDay != 27 {
		t.Errorf("stored day = %v, want 27", reread.ExpectedSalaryDay)
	}
}

func TestNewSalaryAccountHasZeroBalanceInNaira(t *testing.T) {
	pool, userID := newUser(t)
	ctx := context.Background()
	payment := fake.NewPayment()
	store := salary.NewStore(pool)

	if _, err := store.Provision(ctx, payment, userID, "ada@example.com"); err != nil {
		t.Fatalf("Provision() error = %v", err)
	}

	balance, err := store.Balance(ctx, userID)
	if err != nil {
		t.Fatalf("Balance() error = %v", err)
	}
	if balance.AmountMinor != 0 {
		t.Errorf("balance = %d, want 0 for a new account", balance.AmountMinor)
	}
	if balance.Currency != "NGN" {
		t.Errorf("currency = %q, want NGN", balance.Currency)
	}

	if _, err := store.Balance(ctx, "no-such-user"); err == nil {
		t.Error("Balance() for a user without an account = nil error, want not found")
	}
}

func TestConcurrentProvisioningIssuesOneAccount(t *testing.T) {
	pool, userID := newUser(t)
	ctx := context.Background()
	payment := fake.NewPayment()
	store := salary.NewStore(pool)

	var succeeded, refused int32
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := store.Retry(ctx, payment, userID, "ada@example.com"); err != nil {
				if !errors.Is(err, salary.ErrActive) {
					t.Errorf("Retry() error = %v, want nil or ErrActive", err)
					return
				}
				atomic.AddInt32(&refused, 1)
				return
			}
			atomic.AddInt32(&succeeded, 1)
		}()
	}
	wg.Wait()

	if got := atomic.LoadInt32(&succeeded); got != 1 {
		t.Errorf("successful retries = %d, want exactly 1", got)
	}
	if payment.ProvisionCalls() != 1 {
		t.Errorf("provider calls = %d, want 1 (concurrent retries must not orphan an account)", payment.ProvisionCalls())
	}
}

func TestProvisioningFailureReasonIsSanitized(t *testing.T) {
	pool, userID := newUser(t)
	ctx := context.Background()
	payment := fake.NewPayment()
	store := salary.NewStore(pool)

	payment.SetProvisionError(errors.New("paystack: bad gateway for acct 9988776655 token=secret"))
	if _, err := store.Provision(ctx, payment, userID, "ada@example.com"); err == nil {
		t.Fatal("Provision() = nil error, want provider failure")
	}

	account, err := store.Get(ctx, userID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if strings.Contains(account.FailureReason, "9988776655") || strings.Contains(account.FailureReason, "secret") {
		t.Errorf("failure reason = %q, leaks provider internals", account.FailureReason)
	}
	if account.FailureReason != "provisioning failed" {
		t.Errorf("failure reason = %q, want the fixed reason", account.FailureReason)
	}
}

func TestProviderStatusIsAccepted(t *testing.T) {
	pool, userID := newUser(t)
	ctx := context.Background()
	payment := fake.NewPayment()
	store := salary.NewStore(pool)

	// The fake always issues an active account; assert the stored status matches
	// the provider rather than whatever the row defaulted to.
	payment.SetSalaryAccount(provider.SalaryAccount{
		ProviderReference: "ps-active",
		AccountNumber:     "0123456789",
		AccountName:       "PAYSPLIT TEST USER",
		BankName:          "Test Bank",
		Status:            provider.SalaryAccountActive,
	})
	account, err := store.Provision(ctx, payment, userID, "ada@example.com")
	if err != nil {
		t.Fatalf("Provision() error = %v", err)
	}
	if account.Status != string(provider.SalaryAccountActive) {
		t.Errorf("status = %q, want active", account.Status)
	}
	if account.AccountName != "PAYSPLIT TEST USER" {
		t.Errorf("account name = %q, want the provider's name", account.AccountName)
	}
}
