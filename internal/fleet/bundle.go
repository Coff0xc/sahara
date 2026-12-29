// Package fleet handles local, bounded enrollment artifacts. The device
// operator obtains the bundle digest and expected origin over a trusted
// channel independently of the encrypted file.
package fleet

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/fernet"
)

const (
	MaxBundleBytes    = 128 << 10
	MaxCABytes        = 32 << 10
	MaxRecipientBytes = 2048
	MaxValidity       = 24 * time.Hour
	Format            = "sahara-fleet-device-v1"
)

var (
	ErrBundle = errors.New("cannot verify node bundle, recipient, origin, time or expected digest")
	ErrCA     = errors.New("expected one valid self-signed CA certificate in PEM format")
)

// Bundle is never serialized directly to CLI output, logs or the hub catalog.
// All fields are explicit. No environment string or filesystem path is accepted.
type Bundle struct {
	ID             string `json:"id"`
	Origin         string `json:"origin"`
	BatchID        string `json:"batch_id"`
	Created        int64  `json:"created"`
	Expires        int64  `json:"expires"`
	Recipient      string `json:"recipient"`
	CA             []byte `json:"ca"`
	SensorToken    string `json:"sensor_token"`
	PrivacyKey     string `json:"privacy_key"`
	CorrelationKey string `json:"correlation_key"`
	EvidenceKey    string `json:"evidence_key"`
	PersonaSeed    string `json:"persona_seed"`
}

type wire struct {
	Format string `json:"format"`
	Bundle
}

func GenerateKey() (identity, recipient string, err error) {
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		return "", "", ErrBundle
	}
	return key.String(), key.Recipient().String(), nil
}

func SHA256(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func ValidOrigin(raw string) bool {
	if len(raw) > 300 || !strings.HasPrefix(raw, "https://") || strings.ContainsAny(raw, "%\\#?") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Path != "" || u.Opaque != "" || u.String() != raw || u.Host == "" || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != p {
			return false
		}
	}
	host := u.Hostname()
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.String() == host && strings.HasPrefix(u.Host, "[") == ip.Is6() && !ip.Is4In6() && !ip.IsUnspecified() && !ip.IsMulticast()
	}
	if len(host) > 253 || strings.Contains(u.Host, "[") || strings.Trim(host, "0123456789.") == "" {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

func CheckCA(data []byte, now time.Time) error {
	if len(data) == 0 || len(data) > MaxCABytes {
		return ErrCA
	}
	data = bytes.TrimSpace(data)
	if !bytes.HasPrefix(data, []byte("-----BEGIN CERTIFICATE-----")) || bytes.Count(data, []byte("-----BEGIN")) != 1 {
		return ErrCA
	}
	block, rest := pem.Decode(data)
	if block == nil || len(bytes.TrimSpace(rest)) != 0 || block.Type != "CERTIFICATE" || len(block.Headers) != 0 {
		return ErrCA
	}
	c, err := x509.ParseCertificate(block.Bytes)
	if err != nil || !c.BasicConstraintsValid || !c.IsCA || !bytes.Equal(c.RawSubject, c.RawIssuer) ||
		c.CheckSignatureFrom(c) != nil || now.Before(c.NotBefore) || !now.Before(c.NotAfter) {
		return ErrCA
	}
	return nil
}

func ValidRecipient(recipient string) bool {
	_, err := parseDeviceRecipient(recipient)
	return err == nil
}

func parseDeviceRecipient(raw string) (age.Recipient, error) {
	if len(raw) > MaxRecipientBytes {
		return nil, ErrBundle
	}
	if strings.HasPrefix(raw, "age1pq1") {
		r, err := age.ParseHybridRecipient(raw)
		if err != nil || r.String() != raw {
			return nil, ErrBundle
		}
		return r, nil
	}
	// Existing device keys must remain usable for enrollment and recovery.
	//lint:ignore SA1019 compatibility with existing classic age recipients
	r, err := age.ParseX25519Recipient(raw)
	if err != nil || r.String() != raw {
		return nil, ErrBundle
	}
	return r, nil
}

func parseDeviceIdentity(raw string) (age.Identity, string, error) {
	if strings.HasPrefix(raw, "AGE-SECRET-KEY-PQ-1") {
		key, err := age.ParseHybridIdentity(raw)
		if err != nil || key.String() != raw {
			return nil, "", ErrBundle
		}
		return key, key.Recipient().String(), nil
	}
	key, err := age.ParseX25519Identity(raw)
	if err != nil || key.String() != raw {
		return nil, "", ErrBundle
	}
	return key, key.Recipient().String(), nil
}

func lowerHex(raw string, n int) bool {
	if len(raw) != n || strings.ToLower(raw) != raw {
		return false
	}
	_, err := hex.DecodeString(raw)
	return err == nil
}

func validToken(token string) bool {
	if len(token) != 64 {
		return false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(token)
	return err == nil && len(raw) == 48
}

func (b *Bundle) valid(now time.Time) bool {
	if !config.ValidNodeID(b.ID) || !ValidOrigin(b.Origin) || !lowerHex(b.BatchID, 32) ||
		b.Created <= 0 || b.Expires <= b.Created || b.Expires-b.Created > int64(MaxValidity/time.Second) ||
		now.Unix() < b.Created || now.Unix() >= b.Expires || !ValidRecipient(b.Recipient) || CheckCA(b.CA, now) != nil {
		return false
	}
	if !lowerHex(b.CorrelationKey, 64) || !lowerHex(b.PersonaSeed, 64) || !validToken(b.SensorToken) || !validToken(b.PrivacyKey) || len(b.EvidenceKey) != 44 {
		return false
	}
	if _, err := fernet.ParseKey(b.EvidenceKey); err != nil {
		return false
	}
	if _, err := base64.URLEncoding.Strict().DecodeString(b.EvidenceKey); err != nil {
		return false
	}
	seen := map[string]bool{}
	for _, value := range []string{b.EvidenceKey, b.PrivacyKey, b.CorrelationKey, b.SensorToken, b.PersonaSeed} {
		if seen[value] {
			return false
		}
		seen[value] = true
	}
	return true
}

func Seal(b Bundle) ([]byte, error) {
	return seal(b, Format)
}

// Recovery deliveries are accepted only behind a directory-bound recovery
// receipt. They are never valid inputs to the normal enrollment installer.
const recoveryFormat = "sahara-fleet-restored-device-v1"

func SealRecovery(b Bundle) ([]byte, error) {
	return seal(b, recoveryFormat)
}

func seal(b Bundle, format string) ([]byte, error) {
	if !b.valid(time.Unix(b.Created, 0)) {
		return nil, ErrBundle
	}
	recipient, err := parseDeviceRecipient(b.Recipient)
	if err != nil {
		return nil, ErrBundle
	}
	data, err := json.Marshal(wire{format, b})
	if err != nil {
		return nil, ErrBundle
	}
	defer clear(data)
	var out bytes.Buffer
	w, err := age.Encrypt(&out, recipient)
	if err != nil {
		return nil, ErrBundle
	}
	if n, err := w.Write(data); err != nil || n != len(data) {
		return nil, ErrBundle
	}
	if w.Close() != nil || out.Len() > MaxBundleBytes {
		return nil, ErrBundle
	}
	return out.Bytes(), nil
}

func Open(data []byte, identity, expectedSHA256, expectedID, expectedOrigin string, now time.Time) (Bundle, error) {
	return open(data, identity, expectedSHA256, expectedID, expectedOrigin, now, Format)
}

func OpenRecovery(data []byte, identity, expectedSHA256, expectedID, expectedOrigin string, now time.Time) (Bundle, error) {
	return open(data, identity, expectedSHA256, expectedID, expectedOrigin, now, recoveryFormat)
}

func open(data []byte, identity, expectedSHA256, expectedID, expectedOrigin string, now time.Time, format string) (Bundle, error) {
	if len(data) == 0 || len(data) > MaxBundleBytes || len(identity) > 128 || SHA256(data) != strings.ToLower(expectedSHA256) ||
		!config.ValidNodeID(expectedID) || !ValidOrigin(expectedOrigin) {
		return Bundle{}, ErrBundle
	}
	key, recipient, err := parseDeviceIdentity(identity)
	if err != nil {
		return Bundle{}, ErrBundle
	}
	r, err := age.Decrypt(bytes.NewReader(data), key)
	if err != nil {
		return Bundle{}, ErrBundle
	}
	raw, err := io.ReadAll(io.LimitReader(r, MaxBundleBytes+1))
	defer clear(raw)
	if err != nil || len(raw) > MaxBundleBytes {
		return Bundle{}, ErrBundle
	}
	var w wire
	if json.Unmarshal(raw, &w) != nil || w.Format != format || w.ID != expectedID || w.Origin != expectedOrigin ||
		w.Recipient != recipient || !w.Bundle.valid(now) {
		return Bundle{}, ErrBundle
	}
	// Require byte-identical schema encoding. Reject duplicate, case-folded,
	// extra or non-canonical members even if the JSON decoder would accept it.
	canonical, err := json.Marshal(w)
	defer clear(canonical)
	if err != nil || !bytes.Equal(canonical, raw) {
		return Bundle{}, ErrBundle
	}
	return w.Bundle, nil
}
