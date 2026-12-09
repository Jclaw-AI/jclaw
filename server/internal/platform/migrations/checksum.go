package migrations

import (
	"crypto/sha256"
	"encoding/hex"
)

func checksum(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
