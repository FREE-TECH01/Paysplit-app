// Package dblock derives PostgreSQL advisory lock keys so concurrent work on
// one resource serialises on a stable 64-bit key.
package dblock

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
)

// Key derives a stable advisory lock key from a scope and an identifier, for
// example ("salary-account", userID).
func Key(scope, id string) (int64, error) {
	if scope == "" || id == "" {
		return 0, fmt.Errorf("dblock: scope and id are required")
	}
	sum := sha256.Sum256([]byte(scope + ":" + id))
	key := int64(binary.BigEndian.Uint64(sum[:8]))
	if key < 0 {
		key = -key
	}
	if key == 0 {
		key = 1
	}
	return key, nil
}
