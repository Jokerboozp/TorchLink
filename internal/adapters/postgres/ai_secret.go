package postgres

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"strings"
)

const encryptedSecretPrefix = "enc:v1:"

// SetAISecretKey configures the platform key used to encrypt AI model API keys
// stored in ai_model_config with AES-256-GCM (prefixed with "enc:v1:").
// Existing plaintext values remain readable for seamless upgrades.
func (r *Repository) SetAISecretKey(secret string) {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		r.aiSecretKey = nil
		return
	}
	sum := sha256.Sum256([]byte("torchlink:ai-model-secret:v1:" + secret))
	r.aiSecretKey = sum[:]
}

// EncryptAISecret encrypts an AI or embedding API key with the configured secret key.
func (r *Repository) EncryptAISecret(plain string) (string, error) {
	return r.encryptAISecret(plain)
}

// DecryptAISecret decrypts a stored AI or embedding API key, keeping legacy plaintext readable.
func (r *Repository) DecryptAISecret(stored string) (string, error) {
	return r.decryptAISecret(stored)
}

func (r *Repository) encryptAISecret(plain string) (string, error) {
	if plain == "" || len(r.aiSecretKey) == 0 || strings.HasPrefix(plain, encryptedSecretPrefix) {
		return plain, nil
	}
	block, err := aes.NewCipher(r.aiSecretKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	ciphertext := gcm.Seal(nonce, nonce, []byte(plain), nil)
	return encryptedSecretPrefix + base64.StdEncoding.EncodeToString(ciphertext), nil
}

func (r *Repository) decryptAISecret(stored string) (string, error) {
	if !strings.HasPrefix(stored, encryptedSecretPrefix) {
		// Backward-compatible with legacy plaintext records.
		return stored, nil
	}
	if len(r.aiSecretKey) == 0 {
		return "", errors.New("AI secret key is not configured to decrypt stored API key")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, encryptedSecretPrefix))
	if err != nil {
		return "", errors.New("stored AI API key ciphertext is malformed")
	}
	block, err := aes.NewCipher(r.aiSecretKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("stored AI API key ciphertext is truncated")
	}
	nonce, ciphertext := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", errors.New("failed to decrypt stored AI API key")
	}
	return string(plain), nil
}
