package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
)

// verificationKey resolves the dedicated MFA encryption key. It deliberately
// never falls back to the JWT signing key: session-key rotation must not make
// stored TOTP secrets undecryptable.
func verificationKey(cfg VerificationConfig) ([]byte, error) {
	encoded, source := cfg.EncryptionKey, "auth.verification.encryptionKey"
	if cfg.EncryptionKeyFile != "" {
		raw, err := os.ReadFile(cfg.EncryptionKeyFile)
		if err != nil {
			return nil, fmt.Errorf("read verification encryption key: %w", err)
		}
		encoded, source = string(raw), "auth.verification.encryptionKeyFile"
	}
	encoded = strings.TrimSpace(encoded)
	if encoded == "" {
		return nil, errors.New("auth.verification.encryptionKey or auth.verification.encryptionKeyFile is required")
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("%s must contain base64", source)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("%s must decode to 32 bytes", source)
	}
	return key, nil
}

func verificationCipher(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("verification encryption key must contain 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func sealVerification(aead cipher.AEAD, value, purpose string) (string, error) {
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(aead.Seal(nonce, nonce, []byte(value), []byte(purpose))), nil
}

func openVerification(aead cipher.AEAD, value, purpose string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(raw) < aead.NonceSize()+aead.Overhead() {
		return "", ErrVerificationInvalid
	}
	plain, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], []byte(purpose))
	if err != nil {
		return "", ErrVerificationInvalid
	}
	return string(plain), nil
}
