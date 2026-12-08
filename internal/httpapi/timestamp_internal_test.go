package httpapi

import (
	"testing"
	"time"
)

// plusThree is a stand-in for a deployment zone ahead of UTC, built without
// tzdata so the test reads the same everywhere.
var plusThree = time.FixedZone("UTC+03", 3*60*60)

// TestFormatTimestampRendersUTCWhateverTheZone pins the rule the whole wire
// format rests on: a moment stored in any zone leaves as RFC 3339 in UTC, so
// the same instant reads the same way from Lagos and from London. The expected
// strings are literals from the spec's one allowed form, not a recomputation
// of what the helper does.
func TestFormatTimestampRendersUTCWhateverTheZone(t *testing.T) {
	utcMoment := time.Date(2026, 3, 12, 9, 0, 0, 0, time.UTC)
	// The same instant, read in a zone three hours ahead of UTC.
	storedLocally := time.Date(2026, 3, 12, 12, 0, 0, 0, plusThree)

	for _, moment := range []time.Time{utcMoment, storedLocally} {
		if got, want := formatTimestamp(moment), "2026-03-12T09:00:00Z"; got != want {
			t.Errorf("formatTimestamp(%s) = %q, want %q", moment, got, want)
		}
	}
}

// TestFormatStatementDayNamesTheUTCDay pins the statement boundary's day: a
// boundary that falls on one local day belongs to the previous UTC day, and
// the download's filename has to say which.
func TestFormatStatementDayNamesTheUTCDay(t *testing.T) {
	boundary := time.Date(2026, 6, 1, 0, 30, 0, 0, plusThree)
	if got, want := formatStatementDay(boundary), "20260531"; got != want {
		t.Errorf("formatStatementDay(%s) = %q, want %q", boundary, got, want)
	}
}

// TestFormatOptionalTimestampKeepsTheNilMeaning pins what the wire carries for
// a moment a User has not reached yet: an absent field, not an empty string.
func TestFormatOptionalTimestampKeepsTheNilMeaning(t *testing.T) {
	if got := formatOptionalTimestamp(nil); got != nil {
		t.Errorf("formatOptionalTimestamp(nil) = %#v, want nil", got)
	}

	moment := time.Date(2026, 3, 12, 12, 0, 0, 0, plusThree)
	if got, want := formatOptionalTimestamp(&moment), "2026-03-12T09:00:00Z"; got != want {
		t.Errorf("formatOptionalTimestamp(%s) = %#v, want %q", moment, got, want)
	}
}
