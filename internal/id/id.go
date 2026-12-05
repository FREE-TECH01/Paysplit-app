// Package id generates opaque, prefixed identifiers for database rows.
package id

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
)

// New returns a random identifier with the given prefix, for example "je_" or
// "kyc_".
func New(prefix string) (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("id: generate identifier: %w", err)
	}
	return prefix + hex.EncodeToString(buf[:]), nil
}
