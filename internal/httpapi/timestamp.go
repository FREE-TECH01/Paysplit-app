package httpapi

import "time"

// formatTimestamp renders a stored moment as the single wire form spec §16
// admits for every timestamp the API emits: RFC 3339 in UTC.
//
// PostgreSQL hands timestamptz values back in the process's local zone, so a
// handler that formats one without normalising it first publishes an offset
// that changes with wherever the API is deployed — the same instant reads
// differently in Lagos and in London. Every timestamp in a response body, a
// CSV cell, or a cursor payload goes through here, so a new handler cannot
// drift from that rule by forgetting a .UTC() call.
func formatTimestamp(moment time.Time) string {
	return moment.UTC().Format(time.RFC3339)
}

// formatStatementDay renders one statement boundary as the day it covers in
// UTC. It is the date half of the CSV download's filename, and it reads from
// the same normalised instant as the movement rows inside the file, so the
// name of a statement never disagrees with its contents.
func formatStatementDay(day time.Time) string {
	return day.UTC().Format("20060102")
}

// formatOptionalTimestamp renders a moment a User may not have reached yet —
// an email not yet verified, a pay-in not yet confirmed — as the same RFC 3339
// UTC string, or nil when there is no moment at all. The nil is what the wire
// carries for "has not happened", so a handler reads the field straight into a
// payload instead of hand-rolling the guard and the formatting separately.
func formatOptionalTimestamp(moment *time.Time) any {
	if moment == nil {
		return nil
	}
	return formatTimestamp(*moment)
}
