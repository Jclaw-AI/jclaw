package people

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const (
	peopleVaultKeyBytes = 32
	peopleVaultIVBytes  = 12
)

func (s *Service) encryptVaultValue(plaintext string) (string, error) {
	key, err := s.vaultKey()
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
	iv := make([]byte, peopleVaultIVBytes)
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	ciphertextWithTag := gcm.Seal(nil, iv, []byte(plaintext), nil)
	tagOffset := len(ciphertextWithTag) - gcm.Overhead()
	out := make([]byte, 0, peopleVaultIVBytes+gcm.Overhead()+len(plaintext))
	out = append(out, iv...)
	out = append(out, ciphertextWithTag[tagOffset:]...)
	out = append(out, ciphertextWithTag[:tagOffset]...)
	return base64.StdEncoding.EncodeToString(out), nil
}

func (s *Service) decryptVaultValue(ciphertext string) (string, error) {
	key, err := s.vaultKey()
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(ciphertext)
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
	if len(raw) < peopleVaultIVBytes+gcm.Overhead()+1 {
		return "", errors.New("ciphertext too short")
	}
	iv := raw[:peopleVaultIVBytes]
	tag := raw[peopleVaultIVBytes : peopleVaultIVBytes+gcm.Overhead()]
	encrypted := raw[peopleVaultIVBytes+gcm.Overhead():]
	combined := append(append([]byte{}, encrypted...), tag...)
	plain, err := gcm.Open(nil, iv, combined, nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func (s *Service) vaultKey() ([]byte, error) {
	if raw := strings.TrimSpace(s.config.VaultKey); raw != "" {
		if key, err := base64.StdEncoding.DecodeString(raw); err == nil && len(key) == peopleVaultKeyBytes {
			return key, nil
		}
	}
	keyFile := strings.TrimSpace(s.config.VaultKeyFile)
	if keyFile == "" {
		return nil, errors.New("vault key file is not configured")
	}
	key, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, err
	}
	if len(key) != peopleVaultKeyBytes {
		return nil, errors.New("vault key must be 32 bytes")
	}
	return key, nil
}

func peopleDefaultVaultKeyFile(harnessDir string) string {
	if strings.TrimSpace(harnessDir) == "" {
		return ""
	}
	return filepath.Join(harnessDir, "data", ".vault-key.bin")
}
