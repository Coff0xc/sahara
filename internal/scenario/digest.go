package scenario

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
)

// BundleDigest returns a stable SHA-256 over the JSON encoding of a validated bundle.
// The digest identifies the exact scenario artifacts and credential bindings;
// it does not attest that a node applied them.
func BundleDigest(bundle *Bundle) (string, error) {
	if bundle == nil {
		return "", errors.New("scenario bundle is required")
	}
	if err := bundle.Validate(); err != nil {
		return "", err
	}
	encoded, err := json.Marshal(bundle)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:]), nil
}
