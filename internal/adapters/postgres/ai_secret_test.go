package postgres

import (
	"strings"
	"testing"
)

func TestAISecretEncryptionAndLegacyCompatibility(t *testing.T) {
	r := &Repository{}
	r.SetAISecretKey("platform-jwt-secret-value-at-least-32-chars")

	plain := "sk-deepseek-live-secret-123456"
	enc, err := r.encryptAISecret(plain)
	if err != nil {
		t.Fatalf("encryptAISecret: %v", err)
	}
	if !strings.HasPrefix(enc, encryptedSecretPrefix) || strings.Contains(enc, plain) {
		t.Fatalf("expected encrypted enc:v1: value, got %q", enc)
	}
	got, err := r.decryptAISecret(enc)
	if err != nil {
		t.Fatalf("decryptAISecret: %v", err)
	}
	if got != plain {
		t.Fatalf("decrypt mismatch: got %q want %q", got, plain)
	}

	// Legacy plaintext records must remain readable without error.
	legacy, err := r.decryptAISecret("sk-legacy-plaintext")
	if err != nil || legacy != "sk-legacy-plaintext" {
		t.Fatalf("legacy decrypt = %q, %v", legacy, err)
	}

	// Wrong key must reject decryption.
	other := &Repository{}
	other.SetAISecretKey("different-platform-secret-key-at-least-32-chars")
	if _, err := other.decryptAISecret(enc); err == nil {
		t.Fatal("expected decryption failure with wrong key")
	}
}
