package hexid

import (
	"crypto/rand"
	"encoding/hex"
)

// Random is 6 random bytes as hex: the ids of alerts and ledger lines.
func Random() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}
