// Package notifications implements the transactional outbox (issue 15,
// spec §13): business events write notification rows in the caller's
// transaction, the event matrix decides channels and class, deduplication is
// per event, recipient, and channel, and a worker delivers the email channel
// with bounded retries. In-app notifications live in the same table.
package notifications

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/id"
)

// Event keys of the matrix (spec §13).
const (
	EventWelcome               = "welcome"
	EventVerificationResult    = "verification_result"
	EventSalaryReceived        = "salary_received"
	EventDisbursementReceipt   = "disbursement_receipt"
	EventTransferFailed        = "transfer_failed"
	EventSplitCompleted        = "split_completed"
	EventSplitPartial          = "split_partial"
	EventSplitFailed           = "split_failed"
	EventInsufficientFunds     = "insufficient_funds"
	EventUpcomingSplitReminder = "upcoming_split_reminder"
	EventMonthlySummary        = "monthly_split_summary"
	EventSecurityAlert         = "security_alert"
)

// Channels and classes of the matrix.
const (
	ChannelEmail   = "email"
	ChannelInApp   = "in_app"
	ClassMandatory = "mandatory"
	ClassOptional  = "optional"
)

// Status values of a notification row. An in-app row is delivered by
// existing: its status is sent from the moment it is written. An email row
// starts pending and the worker moves it to sent or dead.
const (
	StatusPending = "pending"
	StatusSent    = "sent"
	StatusDead    = "dead"
)

// Event is one matrix row: which channels the event goes to and whether it
// is mandatory (spec §13 event matrix).
type Event struct {
	Key       string
	Email     bool
	InApp     bool
	Mandatory bool
}

// Matrix is the event matrix from spec §13. Mandatory notices ignore
// preferences (story 97); optional alerts can be muted.
var Matrix = map[string]Event{
	EventWelcome:               {Key: EventWelcome, Email: true, InApp: true, Mandatory: true},
	EventVerificationResult:    {Key: EventVerificationResult, Email: true, InApp: true, Mandatory: true},
	EventSalaryReceived:        {Key: EventSalaryReceived, Email: true, InApp: true},
	EventDisbursementReceipt:   {Key: EventDisbursementReceipt, Email: true, InApp: true, Mandatory: true},
	EventTransferFailed:        {Key: EventTransferFailed, Email: true, InApp: true, Mandatory: true},
	EventSplitCompleted:        {Key: EventSplitCompleted, InApp: true},
	EventSplitPartial:          {Key: EventSplitPartial, InApp: true},
	EventSplitFailed:           {Key: EventSplitFailed, InApp: true},
	EventInsufficientFunds:     {Key: EventInsufficientFunds, InApp: true},
	EventUpcomingSplitReminder: {Key: EventUpcomingSplitReminder, InApp: true},
	EventMonthlySummary:        {Key: EventMonthlySummary, Email: true, InApp: true},
	EventSecurityAlert:         {Key: EventSecurityAlert, InApp: true, Mandatory: true},
}

// ErrUnknownEvent reports an event key the matrix does not describe: a
// caller cannot invent an event with no channel or class of its own.
var ErrUnknownEvent = errors.New("notifications: unknown event key")

// ErrMandatoryImmutable reports an attempt to mute a mandatory notice: those
// always send (story 97).
var ErrMandatoryImmutable = errors.New("notifications: mandatory notices cannot be muted")

// ErrNotFound reports a notification that does not belong to the User.
var ErrNotFound = errors.New("notifications: notification not found")

// EnqueueInput is one business event's hand-off to the outbox.
type EnqueueInput struct {
	EventKey string
	UserID   string
	Title    string
	Body     string
	// OccurrenceID names one occurrence of a recurring event: a salary
	// payment, a Transfer campaign, a login. Deduplication is per
	// occurrence, so a retried business event finds its rows already
	// written while a second occurrence of the same event still notifies
	// (story 98). One-shot events leave it empty.
	OccurrenceID string
}

// dedupeKey is the identity the unique index enforces: the matrix event plus
// the occurrence that triggered it.
func (in EnqueueInput) dedupeKey() string {
	if in.OccurrenceID == "" {
		return in.EventKey
	}
	return in.EventKey + ":" + in.OccurrenceID
}

// Enqueue writes the event's notification rows inside the caller's
// transaction, so the outbox and the business event commit together or not
// at all (spec §13). The matrix decides the channels; optional events check
// the recipient's preferences first; deduplication is per event, recipient,
// and channel, so a retried business event finds its rows already written
// (story 98).
func Enqueue(ctx context.Context, tx pgx.Tx, in EnqueueInput) error {
	event, ok := Matrix[in.EventKey]
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownEvent, in.EventKey)
	}
	if in.UserID == "" {
		return errors.New("notifications: a recipient is required")
	}

	if !event.Mandatory {
		muted, err := isMuted(ctx, tx, in.UserID, in.EventKey)
		if err != nil {
			return err
		}
		if muted {
			return nil
		}
	}

	title := in.Title
	if title == "" {
		title = in.EventKey
	}
	for _, channel := range []string{ChannelEmail, ChannelInApp} {
		enabled := (channel == ChannelEmail && event.Email) || (channel == ChannelInApp && event.InApp)
		if !enabled {
			continue
		}
		class := ClassOptional
		if event.Mandatory {
			class = ClassMandatory
		}
		// An in-app row is delivered by existing; only the email channel
		// waits for the worker.
		status := StatusPending
		sentAt := "NULL"
		if channel == ChannelInApp {
			status = StatusSent
			sentAt = "now()"
		}
		notificationID, err := id.New("nt_")
		if err != nil {
			return fmt.Errorf("notifications: %w", err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO notifications
			 (id, user_id, type, title, body, event_key, channel, class, status, sent_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, `+sentAt+`)
			 ON CONFLICT (event_key, user_id, channel) WHERE event_key <> '' DO NOTHING`,
			notificationID, in.UserID, in.EventKey, title, in.Body,
			in.dedupeKey(), channel, class, status); err != nil {
			return fmt.Errorf("notifications: enqueue %s: %w", channel, err)
		}
	}
	return nil
}

// isMuted reports whether the recipient has muted an optional event.
func isMuted(ctx context.Context, tx pgx.Tx, userID, eventKey string) (bool, error) {
	var muted bool
	err := tx.QueryRow(ctx,
		`SELECT muted FROM notification_preferences WHERE user_id = $1 AND event_key = $2 AND muted`,
		userID, eventKey).Scan(&muted)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("notifications: read preference: %w", err)
	}
	return muted, nil
}
