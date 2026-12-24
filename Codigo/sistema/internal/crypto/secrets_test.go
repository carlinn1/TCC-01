package crypto

import (
	"bytes"
	"encoding/base64"
	"testing"
)

func TestSealerAES256GCMRoundTripAndTamperRejection(t *testing.T) {
	if _, err := NewSealer([]byte("short-key")); err == nil {
		t.Fatal("key != 32 bytes must fail closed")
	}
	key := bytes.Repeat([]byte("k"), KeySize)
	sealer, err := NewSealer(key)
	if err != nil {
		t.Fatalf("NewSealer failed: %v", err)
	}

	enc, err := sealer.Encrypt("ghp_super_secret_token_123")
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}
	dec, err := sealer.Decrypt(enc)
	if err != nil || dec != "ghp_super_secret_token_123" {
		t.Fatalf("Decrypt mismatch: err=%v dec=%q", err, dec)
	}

	// Flip 1 byte in ciphertext -> GCM auth must fail
	raw, _ := base64.StdEncoding.DecodeString(enc)
	raw[len(raw)-1] ^= 0xFF
	tampered := base64.StdEncoding.EncodeToString(raw)
	if _, err := sealer.Decrypt(tampered); err == nil {
		t.Fatal("tampered ciphertext must be rejected")
	}
}
