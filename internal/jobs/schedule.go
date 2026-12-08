package jobs

import "time"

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

// monthlySummaryWindow summarizes the previous local month and is due only on
// the 1st of the month in Africa/Lagos (spec §15), so a tick that runs on the
// 2nd or later does not fire it. The key names the month being summarized, so
// the summary is sent once per month.
func monthlySummaryWindow(now time.Time) (string, bool) {
	local := now.In(lagos)
	if local.Day() != 1 {
		return "", false
	}
	return local.AddDate(0, -1, 0).Format("2006-01"), true
}
