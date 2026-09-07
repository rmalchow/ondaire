package nodemgmt

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
)

// Hashing parameters. These must stay at or above the node's own floor
// (ONDAIRE_KDF_MIN_ITERS in esp32/main/auth.h), which the node enforces rather than
// trusting what it is sent — a client offering `iterations: 1` would store a hash
// that is trivially reversible, and nothing about the node would look wrong
// afterwards.
const (
	kdfName    = "pbkdf2-sha256"
	kdfIters   = 20000 // matches ONDAIRE_KDF_ITERS; must stay >= ONDAIRE_KDF_MIN_ITERS
	saltLen    = 16
	minCredLen = 8 // matches ONDAIRE_CRED_MIN_LEN
)

// ErrCredentialTooShort mirrors the node's own length rule, so an operator finds
// out before a round trip rather than after one.
var ErrCredentialTooShort = errors.New("nodemgmt: credential must be at least 8 characters")

// NewRotation hashes a new credential for SetCredential. The plaintext is used here
// and discarded: what travels is a salt and a hash, so the new credential — which
// is not yet in use and may well be reused elsewhere — never crosses the LAN at
// all, even though the CURRENT one does on every request (design D2).
func NewRotation(plaintext string) (Rotation, error) {
	if len(plaintext) < minCredLen {
		return Rotation{}, ErrCredentialTooShort
	}
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return Rotation{}, err
	}
	sum, err := pbkdf2.Key(sha256.New, plaintext, salt, kdfIters, sha256.Size)
	if err != nil {
		return Rotation{}, err
	}
	return Rotation{
		KDF:        kdfName,
		Iterations: kdfIters,
		Salt:       hex.EncodeToString(salt),
		Hash:       hex.EncodeToString(sum),
	}, nil
}
