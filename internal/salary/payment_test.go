package salary_test

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/auth"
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

func TestSalaryReceiptCreatesOnePaymentAndLedgerEntry(t *testing.T) {
	pool, userID, account := newPaidUser(t)
	ctx := t.Context()
	store := salary.NewStore(pool)

	credited, err := store.RecordSalaryReceipt(ctx, account, salaryEvent("ps-ref-1", 25_000_00, time.Date(2026, 3, 12, 9, 0, 0, 0, time.UTC)))
	if err != nil {
		t.Fatalf("RecordSalaryReceipt() error = %v", err)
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

	// Salary received is the matrix event for the incoming payment. A
	// receipt is per disbursement, so the incoming salary alone does not
	// write one (spec §13).
	var received, receipts int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FILTER (WHERE type = 'salary_received'),
		        count(*) FILTER (WHERE type = 'disbursement_receipt')
		 FROM notifications WHERE user_id = $1`, userID).Scan(&received, &receipts); err != nil {
		t.Fatalf("count notifications: %v", err)
	}
	if received != 2 {
		t.Errorf("salary_received notifications = %d, want 2 (email + in-app)", received)
	}
	if receipts != 0 {
		t.Errorf("disbursement_receipt notifications = %d, want 0 before any disbursement", receipts)
	}
}

func TestDuplicateReceiptCreatesNoSecondPayment(t *testing.T) {
	pool, userID, account := newPaidUser(t)
	ctx := t.Context()
	store := salary.NewStore(pool)
	event := salaryEvent("ps-ref-2", 30_000_00, time.Date(2026, 4, 5, 9, 0, 0, 0, time.UTC))

	if _, err := store.RecordSalaryReceipt(ctx, account, event); err != nil {
		t.Fatalf("RecordSalaryReceipt() error = %v", err)
	}
	// A redelivery of the same charge must not credit the salary twice.
	if _, err := store.RecordSalaryReceipt(ctx, account, event); err == nil {
		t.Error("duplicate RecordSalaryReceipt() = nil error, want the duplicate refused")
	}

	balance, err := ledger.NewStore(pool).Balance(ctx, "SALARY_ACCOUNT:"+userID)
	if err != nil {
		t.Fatalf("Balance() error = %v", err)
	}
	if balance != 30_000_00 {
		t.Errorf("salary account balance = %d, want 3000000 (credited once)", balance)
	}
}

// TestRedeliveryUnderDifferentReferenceIsRefused covers the provider event
// claim rather than the provider reference: a provider that re-sends the same
// event under a new reference must still record the salary once.
func TestRedeliveryUnderDifferentReferenceIsRefused(t *testing.T) {
	pool, userID, account := newPaidUser(t)
	ctx := t.Context()
	store := salary.NewStore(pool)
	when := time.Date(2026, 3, 12, 9, 0, 0, 0, time.UTC)

	first := salaryEvent("ps-ref-100", 40_000_00, when)
	if _, err := store.RecordSalaryReceipt(ctx, account, first); err != nil {
		t.Fatalf("RecordSalaryReceipt() error = %v", err)
	}

	// Same provider event, different provider reference.
	replayed := salaryEvent("ps-ref-101", 40_000_00, when)
	replayed.EventID = first.EventID
	if _, err := store.RecordSalaryReceipt(ctx, account, replayed); !errors.Is(err, salary.ErrDuplicateReceipt) {
		t.Fatalf("RecordSalaryReceipt() error = %v, want ErrDuplicateReceipt", err)
	}

	var payments int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM salary_payments WHERE user_id = $1`, userID).Scan(&payments); err != nil {
		t.Fatalf("count payments: %v", err)
	}
	if payments != 1 {
		t.Errorf("salary payments = %d, want 1", payments)
	}
	balance, err := ledger.NewStore(pool).Balance(ctx, "SALARY_ACCOUNT:"+userID)
	if err != nil {
		t.Fatalf("Balance() error = %v", err)
	}
	if balance != 40_000_00 {
		t.Errorf("salary account balance = %d, want 4000000 (recorded once)", balance)
	}
}

// TestDistinctUsersGetDistinctAccountNumbers guards the attribution the incoming
// credit depends on: a shared account number would make a payment ambiguous.
func TestDistinctUsersGetDistinctAccountNumbers(t *testing.T) {
	ctx := t.Context()
	pool, _, account := newPaidUser(t)
	store := salary.NewStore(pool)
	payment := fake.NewPayment()

	authStore := auth.NewStore(pool)
	if _, _, err := authStore.Register(ctx, "Grace", "Hopper", "grace@example.com", "correct-horse-12"); err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	var otherID string
	if err := pool.QueryRow(ctx, `SELECT id FROM users WHERE email = 'grace@example.com'`).Scan(&otherID); err != nil {
		t.Fatalf("find user: %v", err)
	}
	other, err := store.Provision(ctx, payment, otherID, "grace@example.com")
	if err != nil {
		t.Fatalf("Provision() error = %v", err)
	}
	if account.AccountNumber == other.AccountNumber {
		t.Errorf("both users hold account number %q; a credit between them would be ambiguous", account.AccountNumber)
	}

	// Each user's own number attributes the payment to that user.
	credited, err := store.SalaryReceiptForEvent(ctx, provider.PaymentEvent{
		EventID: "evt-attrib", Type: "charge.success", Reference: "ps-ref-attrib",
		AmountMinor: 12_000_00, Currency: "NGN", Destination: other.AccountNumber,
		OccurredAt: time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("SalaryReceiptForEvent() error = %v", err)
	}
	if credited.UserID != otherID {
		t.Errorf("attributed to %q, want %q", credited.UserID, otherID)
	}
}
