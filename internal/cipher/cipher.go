// Package cipher seals sensitive identifiers at rest with AES-256-GCM
// (spec §17). Every Seal call uses a fresh random nonce, so equal plaintexts
// never produce equal ciphertext; Open authenticates the value and fails on
// any tampering or wrong key.
package cipher

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
)

// ErrOpen reports a value that failed authentication: tampered, truncated, or
// sealed under a different key.
var ErrOpen = errors.New("cipher: cannot open sealed value")

// Box seals and opens values under one AES-256 key.
type Box struct {
	gcm cipher.AEAD
}

// New builds a Box from a 32-byte AES-256 key.
func New(key []byte) (*Box, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("cipher: key must be 32 bytes, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("cipher: new cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("cipher: new gcm: %w", err)
	}
	return &Box{gcm: gcm}, nil
}

// Seal encrypts plaintext, returning nonce-prefixed ciphertext.
func (b *Box) Seal(plaintext []byte) ([]byte, error) {
	nonce := make([]byte, b.gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("cipher: read nonce: %w", err)
	}
	return b.gcm.Seal(nonce, nonce, plaintext, nil), nil
}

// Open authenticates and decrypts a Seal output.
func (b *Box) Open(sealed []byte) ([]byte, error) {
	if len(sealed) < b.gcm.NonceSize() {
		return nil, ErrOpen
	}
	nonce, ciphertext := sealed[:b.gcm.NonceSize()], sealed[b.gcm.NonceSize():]
	plaintext, err := b.gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, ErrOpen
	}
	return plaintext, nil
}
