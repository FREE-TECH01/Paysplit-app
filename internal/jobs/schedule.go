package jobs

import (
	"fmt"
	"time"
)

// lagos is Africa/Lagos. It has observed a fixed UTC+1 offset with no daylight
// saving since 1919, so a fixed zone keeps the schedule exact without relying
// on tzdata being installed in the container.
var lagos = time.FixedZone("Africa/Lagos", 60*60)

// paydayReminderHour is the local hour the payday reminder is due (spec §15).
const paydayReminderHour = 8

// Scheduled is one recurring window due at a moment: the job kind and the
// dedupe key that names the window.
type Scheduled struct {
	Kind      Kind
	DedupeKey string
}

type schedule struct {
	kind Kind
	// window returns the key of the window containing now and whether the
	// window is due yet.
	window func(now time.Time) (string, bool)
}

// schedules is the recurring work of spec §15. The order is stable so a tick
// enqueues the same work in the same order.
var schedules = []schedule{
	{kind: KindTransferRetry, window: every(time.Minute)},
	{kind: KindOutboxDispatch, window: every(time.Minute)},
	{kind: KindTransferReconcile, window: every(5 * time.Minute)},
	{kind: KindDVAReconcile, window: every(15 * time.Minute)},
	{kind: KindLedgerReconcile, window: daily},
	{kind: KindSalaryProvisionRetry, window: every(time.Hour)},
	{kind: KindPaydayReminder, window: dailyAt(paydayReminderHour)},
	{kind: KindMonthlySummary, window: monthlySummaryWindow},
	{kind: KindSessionCleanup, window: daily},
	{kind: KindIdempotencyCleanup, window: daily},
}

// DueSchedules lists the windows due at now, before filtering to the kinds the
// runner can actually handle.
func DueSchedules(now time.Time) []Scheduled {
	due := make([]Scheduled, 0, len(schedules))
	for _, s := range schedules {
		key, ready := s.window(now)
		if !ready {
			continue
		}
		due = append(due, Scheduled{Kind: s.kind, DedupeKey: key})
	}
	return due
}

// every buckets time into fixed UTC intervals, so every tick inside the same
// minute (or five minutes) names the same window.
func every(interval time.Duration) func(time.Time) (string, bool) {
	return func(now time.Time) (string, bool) {
		return now.UTC().Truncate(interval).Format(time.RFC3339), true
	}
}

// dailyAt is due from the given hour in Africa/Lagos for the rest of the local
// day. A process that was down at the hour still catches up later that day.
func dailyAt(hour int) func(time.Time) (string, bool) {
	return func(now time.Time) (string, bool) {
		local := now.In(lagos)
		if local.Hour() < hour {
			return local.Format("2006-01-02"), false
		}
		return local.Format("2006-01-02"), true
	}
}

// daily is due once per local date, with no particular hour.
func daily(now time.Time) (string, bool) {
	return now.In(lagos).Format("2006-01-02"), true
}

// previousPayCycle names the Pay Cycle a monthly summary covers: the month
// before now's in Africa/Lagos, as "YYYY-MM".
//
// The previous month is computed from its year and month rather than with
// AddDate(0, -1, 0): subtracting a month from the 31st overflows into the
// current month, so a tick on the last day of every 31-day month would name
// the wrong month. The scheduler keys the window and the handler aggregates
// under it, so both read this one function and cannot disagree.
//
// It names one month, not a backlog: a process that was down for two full
// months sends only the most recent previous month when it recovers. That is
// accepted deliberately -- a summary of a month two pay cycles back is stale
// enough to mislead, and the notification the User is missing is the one for
// the month that just closed.
func previousPayCycle(now time.Time) string {
	local := now.In(lagos)
	year, month := local.Year(), int(local.Month())-1
	if month == 0 {
		year--
		month = 12
	}
	return fmt.Sprintf("%04d-%02d", year, month)
}

// monthlySummaryWindow summarizes the previous local month (spec §15). It is
// due for the whole of the current month in Africa/Lagos, and its key is the
// month being summarized rather than the day, so the summary is sent exactly
// once per calendar month however many ticks fall in it.
//
// Being due from the 1st onward is deliberate. On the 1st it fires when the
// scheduler is up, which is the behaviour the spec asks for; a process that was
// down on the 1st recovers the month's summary on its next tick instead of
// dropping a user-facing notification for good. The enqueue dedupe on
// (kind, dedupe_key) is what makes the difference between "due all month" and
// "sent all month long".
func monthlySummaryWindow(now time.Time) (string, bool) {
	return previousPayCycle(now), true
}
