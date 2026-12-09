package call

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func (s *Service) mattermostMemberLookupTokens(r *http.Request, identity requestauth.Identity) []string {
	tokens := []string{}
	if token := s.userMattermostToken(r, identity); token != "" {
		tokens = append(tokens, token)
	}
	if token := strings.TrimSpace(s.config.MattermostBotToken); token != "" {
		tokens = append(tokens, token)
	}
	return uniqueStrings(tokens)
}

func (s *Service) userMattermostToken(r *http.Request, identity requestauth.Identity) string {
	if r != nil {
		if cookie, err := r.Cookie("MMAUTHTOKEN"); err == nil && strings.TrimSpace(cookie.Value) != "" {
			return strings.TrimSpace(cookie.Value)
		}
	}
	enc := strings.TrimSpace(identity.MattermostTokenEnc)
	if enc == "" {
		return ""
	}
	token, err := s.decryptVaultValue(enc)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(token)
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
	if len(raw) < 12+gcm.Overhead()+1 {
		return "", errors.New("ciphertext too short")
	}
	iv := raw[:12]
	tag := raw[12 : 12+gcm.Overhead()]
	encrypted := raw[12+gcm.Overhead():]
	combined := append(append([]byte{}, encrypted...), tag...)
	plain, err := gcm.Open(nil, iv, combined, nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func (s *Service) vaultKey() ([]byte, error) {
	if raw := strings.TrimSpace(s.config.VaultKey); raw != "" {
		if key, err := base64.StdEncoding.DecodeString(raw); err == nil && len(key) == 32 {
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
	if len(key) != 32 {
		return nil, errors.New("vault key must be 32 bytes")
	}
	return key, nil
}

func callDefaultVaultKeyFile(harnessDir string) string {
	if strings.TrimSpace(harnessDir) == "" {
		return ""
	}
	return filepath.Join(harnessDir, "data", ".vault-key.bin")
}

func uniqueStrings(values []string) []string {
	seen := map[string]struct{}{}
	out := []string{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}
