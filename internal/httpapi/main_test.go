package httpapi_test

import (
	"os"
	"testing"
	"time"
)

// testLocalZone is a zone that is emphatically not UTC, two hours ahead of it.
var testLocalZone = time.FixedZone("TestLocal", 2*60*60)

// TestMain pins the process zone for the whole httpapi test binary.
//
// PostgreSQL hands timestamptz values back in the process's local zone, so a
// handler that emits one without normalising it publishes an offset that only
// looks wrong on a host that is not UTC. Every endpoint test in this package
// asserts the UTC wire form spec §16 admits, and on a UTC CI runner those
// assertions would pass no matter what the handler did. Pinning the zone here
// makes them sensitive everywhere; timestamp_internal_test.go covers the same
// rule for the helper itself with a FixedZone, and the endpoint tests are no
// longer the weak half of that pair.
func TestMain(m *testing.M) {
	time.Local = testLocalZone
	os.Exit(m.Run())
}
