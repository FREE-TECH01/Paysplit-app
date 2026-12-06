// Package cipher tests verify that sensitive identifiers survive an
// encrypt/decrypt round trip, that tampering is rejected, and that a wrong key
// cannot open a sealed value.
package cipher_test

import (
	"bytes"
	"testing"

	"github.com/FREE-TECH01/Paysplit-app/internal/cipher"
)

func TestSealOpenRoundTrip(t *testing.T) {
	key := bytes.Repeat([]byte{0xAB}, 32)
	box, err := cipher.New(key)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	sealed, err := box.Seal([]byte("0123456789"))
	if err != nil {
		t.Fatalf("Seal() error = %v", err)
	}
	if bytes.Contains(sealed, []byte("0123456789")) {
		t.Error("sealed value contains the plaintext")
	}

	opened, err := box.Open(sealed)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	if string(opened) != "0123456789" {
		t.Errorf("Open() = %q, want 0123456789", opened)
	}
}

func TestSealIsNotDeterministic(t *testing.T) {
	key := bytes.Repeat([]byte{0x01}, 32)
	box, err := cipher.New(key)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	first, err := box.Seal([]byte("same"))
	if err != nil {
		t.Fatalf("Seal() error = %v", err)
	}
	second, err := box.Seal([]byte("same"))
	if err != nil {
		t.Fatalf("Seal() error = %v", err)
	}
	if bytes.Equal(first, second) {
		t.Error("sealing the same plaintext twice produced identical ciphertext")
	}
}

func TestOpenRejectsTampering(t *testing.T) {
	key := bytes.Repeat([]byte{0x02}, 32)
	box, err := cipher.New(key)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	sealed, err := box.Seal([]byte("account-number"))
	if err != nil {
		t.Fatalf("Seal() error = %v", err)
	}
	sealed[len(sealed)-1] ^= 0xFF
	if _, err := box.Open(sealed); err == nil {
		t.Error("Open() of tampered ciphertext = nil error, want failure")
	}
}

func TestOpenRejectsWrongKey(t *testing.T) {
	box, err := cipher.New(bytes.Repeat([]byte{0x03}, 32))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	sealed, err := box.Seal([]byte("account-number"))
	if err != nil {
		t.Fatalf("Seal() error = %v", err)
	}
	other, err := cipher.New(bytes.Repeat([]byte{0x04}, 32))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if _, err := other.Open(sealed); err == nil {
		t.Error("Open() with the wrong key = nil error, want failure")
	}
}

func TestNewRejectsWrongKeySize(t *testing.T) {
	if _, err := cipher.New(bytes.Repeat([]byte{0x05}, 16)); err == nil {
		t.Error("New() with a 16-byte key = nil error, want failure")
	}
}
