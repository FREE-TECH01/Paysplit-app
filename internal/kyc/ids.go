package kyc

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
)

func newIDRandom(prefix string) (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("kyc: generate id: %w", err)
	}
	return prefix + hex.EncodeToString(buf[:]), nil
}
