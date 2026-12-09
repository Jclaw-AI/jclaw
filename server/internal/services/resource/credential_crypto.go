package resource

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

const encryptedResourceCredentialPrefix = "enc:v1:"

func (s *Service) protectResourceCredential(plaintext string) (string, error) {
	plaintext = strings.TrimSpace(plaintext)
	if plaintext == "" {
		return "", nil
	}
	key, err := resourceCredentialKeyBytes(s.config.ResourceCredentialKey)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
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
	ciphertext := gcm.Seal(nil, nonce, []byte(plaintext), nil)
	return encryptedResourceCredentialPrefix +
		base64.RawURLEncoding.EncodeToString(nonce) + ":" +
		base64.RawURLEncoding.EncodeToString(ciphertext), nil
}

func (s *Service) openResourceCredential(stored string) (string, error) {
	stored = strings.TrimSpace(stored)
	if stored == "" || !strings.HasPrefix(stored, encryptedResourceCredentialPrefix) {
		return stored, nil
	}
	key, err := resourceCredentialKeyBytes(s.config.ResourceCredentialKey)
	if err != nil {
		return "", err
	}
	rest := strings.TrimPrefix(stored, encryptedResourceCredentialPrefix)
	parts := strings.Split(rest, ":")
	if len(parts) != 2 {
		return "", errors.New("invalid encrypted credential payload")
	}
	nonce, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", fmt.Errorf("decode credential nonce: %w", err)
	}
	ciphertext, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", fmt.Errorf("decode credential ciphertext: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", errors.New("decrypt credential failed")
	}
	return string(plaintext), nil
}

func (s *Service) protectResourceCredentialPatch(patch map[string]any) (map[string]any, error) {
	if patch == nil {
		return patch, nil
	}
	value, ok := patch["secret_payload"]
	if !ok {
		return patch, nil
	}
	secret := strings.TrimSpace(stringFromAny(value))
	if secret == "" {
		patch["secret_payload"] = ""
		return patch, nil
	}
	protected, err := s.protectResourceCredential(secret)
	if err != nil {
		return nil, err
	}
	patch["secret_payload"] = protected
	return patch, nil
}

func resourceCredentialKeyBytes(raw string) ([]byte, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("JCLAW_RESOURCE_CREDENTIAL_KEY is required for credential writes/reveal")
	}
	for _, decode := range []func(string) ([]byte, error){
		base64.RawStdEncoding.DecodeString,
		base64.StdEncoding.DecodeString,
		base64.RawURLEncoding.DecodeString,
		base64.URLEncoding.DecodeString,
		hex.DecodeString,
	} {
		if decoded, err := decode(raw); err == nil && len(decoded) == 32 {
			return decoded, nil
		}
	}
	if len([]byte(raw)) == 32 {
		return []byte(raw), nil
	}
	return nil, errors.New("JCLAW_RESOURCE_CREDENTIAL_KEY must decode to a 32-byte AES-256 key")
}
