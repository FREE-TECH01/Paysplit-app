package salary_test

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/provider/fake"

	"github.com/FREE-TECH01/Paysplit-app/internal/ledger"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
	"github.com/FREE-TECH01/Paysplit-app/internal/salary"
)

func newPaidUser(t *testing.T) (*pgxpool.Pool, string, *salary.Account) {
	t.Helper()
	pool, userID := newUser(t)
	ctx := t.Context()
	payment := fake.NewPayment()
	store := salary.NewStore(pool)
	account, err := store.Provision(ctx, payment, userID, "ada@example.com")
	if err != nil {
		t.Fatalf("Provision() error = %v", err)
	}
	return pool, userID, account
}

func salaryEvent(reference string, amount int64, when time.Time) provider.PaymentEvent {
	return provider.PaymentEvent{
		EventID:     "evt-" + reference,
		Type:        "charge.success",
		Reference:   reference,
		AmountMinor: amount,
		Currency:    "NGN",
		Destination: "fake-salary-account",
		OccurredAt:  when,
	}
}

func TestSalaryCreditCreatesOnePaymentAndLedgerEntry(t *testing.T) {
	pool, userID, account := newPaidUser(t)
	ctx := t.Context()
	store := salary.NewStore(pool)

	credited, err := store.RecordSalaryCredit(ctx, account, salaryEvent("ps-ref-1", 25_000_00, time.Date(2026, 3, 12, 9, 0, 0, 0, time.UTC)))
	if err != nil {
		t.Fatalf("RecordSalaryCredit() error = %v", err)
	}
	if credited.AmountMinor != 25_000_00 {
		t.Errorf("amount = %d, want 2500000", credited.AmountMinor)
	}
	if credited.AllocatedMinor != 0 || credited.RemainingMinor != 25_000_00 {
		t.Errorf("allocated/remaining = %d/%d, want 0/2500000", credited.AllocatedMinor, credited.RemainingMinor)
	}
	if credited.PayCycle != "2026-03" {
		t.Errorf("pay cycle = %q, want 2026-03", credited.PayCycle)
	}
	if credited.UserID != userID {
		t.Errorf("user = %q, want %q", credited.UserID, userID)
	}

	balance, err := ledger.NewStore(pool).Balance(ctx, "SALARY_ACCOUNT:"+userID)
	if err != nil {
		t.Fatalf("Balance() error = %v", err)
	}
	if balance != 25_000_00 {
		t.Errorf("salary account balance = %d, want 2500000", balance)
	}
}

func TestDuplicateCreditCreatesNoSecondPayment(t *testing.T) {
	pool, userID, account := newPaidUser(t)
	ctx := t.Context()
	store := salary.NewStore(pool)
	event := salaryEvent("ps-ref-2", 30_000_00, time.Date(2026, 4, 5, 9, 0, 0, 0, time.UTC))

	if _, err := store.RecordSalaryCredit(ctx, account, event); err != nil {
		t.Fatalf("RecordSalaryCredit() error = %v", err)
	}
	// A redelivery of the same charge must not credit the salary twice.
	if _, err := store.RecordSalaryCredit(ctx, account, event); err == nil {
		t.Error("duplicate RecordSalaryCredit() = nil error, want the duplicate refused")
	}

	balance, err := ledger.NewStore(pool).Balance(ctx, "SALARY_ACCOUNT:"+userID)
	if err != nil {
		t.Fatalf("Balance() error = %v", err)
	}
	if balance != 30_000_00 {
		t.Errorf("salary account balance = %d, want 3000000 (credited once)", balance)
	}
}
