package providers

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
)

// dojahDigest is Dojah's callback digest: a keyed SHA-256 over the raw body,
// hex encoded. Dojah's own webhook contract carries no provider signature, so
// PaySplit keys the check itself rather than comparing a plaintext token that
// anyone who reads one delivery could replay.
func dojahDigest(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// paystackDigest is the digest Paystack publishes for a callback: HMAC-SHA512
// over the raw body, hex encoded, keyed with the webhook secret (spec sections
// 10 and 12).
func paystackDigest(secret string, body []byte) string {
	mac := hmac.New(sha512.New, []byte(secret))
	_, _ = mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// matchesSignature compares a published hex digest with the one computed here
// in constant time. A missing digest never matches: an unconfigured webhook
// refuses every callback rather than accepting an unsigned one.
func matchesSignature(computed, published string) bool {
	if computed == "" || published == "" {
		return false
	}
	return hmac.Equal([]byte(computed), []byte(published))
}
