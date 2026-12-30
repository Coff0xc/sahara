package directoryreview

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/enterprise"
)

const (
	ReceiptFormat = "sahara-directory-receipt-v1"
	MaxReceipt    = 4096
	receiptDomain = "sahara:directory-receipt:v1\x00"
)

// VerifyReceipt checks an independently authorized directory officer's
// attestation of the exact export and site scope. The caller supplies the
// trusted public key separately from the export and the signed receipt.
func VerifyReceipt(raw, export []byte, site string, public ed25519.PublicKey, now time.Time) bool {
	if len(raw) == 0 || len(raw) > MaxReceipt || len(public) != ed25519.PublicKeySize {
		return false
	}
	if _, err := enterprise.ParseBinding(site); err != nil {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	var format, audience, digest, approved, signature string
	if !object(d, map[string]func() bool{
		"format":          ascii(d, &format, len(ReceiptFormat)),
		"site":            ascii(d, &audience, 512),
		"snapshot_sha256": ascii(d, &digest, 64),
		"approved_at":     ascii(d, &approved, 20),
		"signature":       ascii(d, &signature, 128),
	}) || format != ReceiptFormat || audience != site {
		return false
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return false
	}
	if sum := sha256.Sum256(export); digest != hex.EncodeToString(sum[:]) {
		return false
	}
	snapshot, err := parse(export)
	approvedAt, valid := utc(approved)
	if err != nil || !valid || approvedAt.Before(snapshot.captured) || approvedAt.After(now) {
		return false
	}
	body, err := canonical.Marshal(map[string]string{
		"format": format, "site": audience, "snapshot_sha256": digest, "approved_at": approved,
	})
	sig, sigErr := hex.DecodeString(signature)
	return err == nil && sigErr == nil && hex.EncodeToString(sig) == signature &&
		ed25519.Verify(public, append([]byte(receiptDomain), body...), sig)
}
