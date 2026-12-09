package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
)

const (
	vaultKeyBytes = 32
	vaultIVBytes  = 12
)

type Vault struct {
	key []byte
}

func NewVaultFromConfig(envKey string, keyFile string) (*Vault, error) {
	if envKey != "" {
		key, err := base64.StdEncoding.DecodeString(envKey)
		if err == nil && len(key) == vaultKeyBytes {
			return &Vault{key: key}, nil
		}
	}
	if keyFile == "" {
		return nil, errors.New("vault key file is not configured")
	}
	key, err := os.ReadFile(keyFile)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, err
		}
		key = make([]byte, vaultKeyBytes)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(keyFile), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(keyFile, key, 0o600); err != nil {
			return nil, err
		}
	}
	if len(key) != vaultKeyBytes {
		return nil, errors.New("vault key must be 32 bytes")
	}
	return &Vault{key: key}, nil
}

func DefaultVaultKeyFile(harnessDir string) string {
	if harnessDir == "" {
		return ""
	}
	return filepath.Join(harnessDir, "data", ".vault-key.bin")
}

func (v *Vault) EncryptValue(plaintext string) (string, error) {
	block, err := aes.NewCipher(v.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	iv := make([]byte, vaultIVBytes)
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	ciphertextWithTag := gcm.Seal(nil, iv, []byte(plaintext), nil)
	tagOffset := len(ciphertextWithTag) - gcm.Overhead()
	out := make([]byte, 0, vaultIVBytes+gcm.Overhead()+len(plaintext))
	out = append(out, iv...)
	out = append(out, ciphertextWithTag[tagOffset:]...)
	out = append(out, ciphertextWithTag[:tagOffset]...)
	return base64.StdEncoding.EncodeToString(out), nil
}

func (v *Vault) DecryptValue(ciphertext string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(v.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < vaultIVBytes+gcm.Overhead()+1 {
		return "", errors.New("ciphertext too short")
	}
	iv := raw[:vaultIVBytes]
	tag := raw[vaultIVBytes : vaultIVBytes+gcm.Overhead()]
	encrypted := raw[vaultIVBytes+gcm.Overhead():]
	combined := make([]byte, 0, len(encrypted)+len(tag))
	combined = append(combined, encrypted...)
	combined = append(combined, tag...)
	plain, err := gcm.Open(nil, iv, combined, nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}
