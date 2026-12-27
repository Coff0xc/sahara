// Package updates verifies detached signatures over stable Sahara releases.
// It never obtains a key from a release or executes a candidate.
package updates

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
)

const (
	manifestFormat = "sahara-stable-release-v1"
	MaxBinaryBytes = 256 << 20
	maxLifetime    = 90 * 24 * time.Hour
)

var (
	ErrTrust      = errors.New("an independent, pinned Ed25519 update trust list is required")
	ErrSignature  = errors.New("invalid signed stable update manifest or detached signature")
	ErrPolicy     = errors.New("update requires a newer stable release, supported schema, active key and valid time window")
	ErrReplay     = errors.New("update sequence, issue time or stable version does not advance the candidate history")
	ErrRelease    = errors.New("release provenance, checksum inventory or program does not match the release policy")
	digestPattern = regexp.MustCompile("^[0-9a-f]{64}$")
)

func Digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

type epoch struct {
	first uint64
	id    string
	key   ed25519.PublicKey
}

// Trust is a separately administered list of non-overlapping signing epochs.
// The last key alone may authorize a new release. Keep retired keys for history.
type Trust struct{ keys []epoch }

func ReadTrust(raw []byte, pin string) (Trust, error) {
	var doc struct {
		Format string `json:"format"`
		Keys   []struct {
			First uint64 `json:"first_sequence"`
			DER   []byte `json:"spki_der"`
		} `json:"keys"`
	}
	if Digest(raw) != pin || !strictJSON(raw, &doc) || doc.Format != "sahara-update-trust-v1" || len(doc.Keys) == 0 || len(doc.Keys) > 64 {
		return Trust{}, ErrTrust
	}
	var trust Trust
	seen := map[string]bool{}
	var last uint64
	for _, entry := range doc.Keys {
		parsed, err := x509.ParsePKIXPublicKey(entry.DER)
		key, ok := parsed.(ed25519.PublicKey)
		if err != nil || !ok || len(key) != ed25519.PublicKeySize || seen[string(key)] || entry.First <= last {
			return Trust{}, ErrTrust
		}
		last = entry.First
		seen[string(key)] = true
		trust.keys = append(trust.keys, epoch{last, Digest(entry.DER), key})
	}
	return trust, nil
}

func strictJSON(raw []byte, v any) bool {
	if canonical.ValidateUniqueJSONKeys(raw) != nil {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil {
		return false
	}
	// Reject case-insensitive aliases accepted by encoding/json, including
	// competing spellings of the same signed field.
	var fields map[string]any
	if json.Unmarshal(raw, &fields) != nil {
		return false
	}
	return lowerCaseFields(fields)
}

func lowerCaseFields(v any) bool {
	switch object := v.(type) {
	case map[string]any:
		for k, value := range object {
			if !fieldPattern.MatchString(k) || !lowerCaseFields(value) {
				return false
			}
		}
	case []any:
		for _, entry := range object {
			if !lowerCaseFields(entry) {
				return false
			}
		}
	}
	return true
}

var fieldPattern = regexp.MustCompile("^[a-z0-9_./-]+$")

type Artifact struct {
	Target string `json:"target"`
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

type Manifest struct {
	Format     string     `json:"format"`
	Sequence   uint64     `json:"sequence"`
	Issued     time.Time  `json:"issued_at"`
	Expires    time.Time  `json:"expires_at"`
	Key        string     `json:"signer_spki_sha256"`
	Version    string     `json:"version"`
	Schema     int        `json:"control_schema"`
	Commit     string     `json:"commit"`
	Toolchain  string     `json:"go_version"`
	Provenance string     `json:"provenance_sha256"`
	Sums       string     `json:"checksums_sha256"`
	Programs   []Artifact `json:"programs"`
}

func (m Manifest) Bytes() ([]byte, error) {
	b, err := json.Marshal(m)
	return append(b, '\n'), err
}

func (m Manifest) Program(target string) (Artifact, error) {
	for _, entry := range m.Programs {
		if entry.Target == target {
			return entry, nil
		}
	}
	return Artifact{}, ErrRelease
}

func version(raw string) ([3]int, bool) {
	var v [3]int
	parts := strings.Split(raw, ".")
	if len(parts) != len(v) {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 31)
		if err != nil || p != strconv.FormatUint(n, 10) {
			return v, false
		}
		v[i] = int(n)
	}
	return v, true
}

func newer(candidate, base string) bool {
	a, ok := version(candidate)
	b, valid := version(strings.TrimSuffix(base, "-dev"))
	if !ok || !valid {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return strings.HasSuffix(base, "-dev")
}

func (m Manifest) Follows(previous Manifest) error {
	if m.Sequence <= previous.Sequence || m.Issued.Before(previous.Issued) || !newer(m.Version, previous.Version) {
		return ErrReplay
	}
	return nil
}

func (m Manifest) policy(trust Trust, schema int, now time.Time) error {
	if len(trust.keys) == 0 {
		return ErrTrust
	}
	active := trust.keys[len(trust.keys)-1]
	if m.Key != active.id || m.Sequence < active.first || m.Schema != schema || now.Before(m.Issued) || !now.Before(m.Expires) {
		return ErrPolicy
	}
	return nil
}

func (m Manifest) Current(trust Trust, current string, schema int, now time.Time) error {
	if !newer(m.Version, current) {
		return ErrPolicy
	}
	return m.policy(trust, schema, now)
}

// CheckInstalled rechecks the active signing epoch, schema and lifetime of
// an already authenticated local selection. The caller must first match an
// audited activation. New releases must always use Current and Follows.
func (m Manifest) CheckInstalled(trust Trust, schema int, now time.Time) error {
	return m.policy(trust, schema, now)
}

func (m Manifest) validHeader() bool {
	_, stable := version(m.Version)
	return m.Format == manifestFormat && stable && m.Schema > 0 && commitPattern.MatchString(m.Commit) &&
		digestPattern.MatchString(m.Provenance) && digestPattern.MatchString(m.Sums) &&
		!m.Issued.IsZero() && m.Issued.Location() == time.UTC && m.Expires.Location() == time.UTC &&
		m.Expires.After(m.Issued) && m.Expires.Sub(m.Issued) <= maxLifetime
}

// Authenticate checks exact signed bytes, including the final LF. It allows
// expired history. Current must be checked separately before use or staging.
func Authenticate(raw, sig []byte, trust Trust) (Manifest, error) {
	var m Manifest
	if len(sig) != ed25519.SignatureSize || !strictJSON(raw, &m) {
		return Manifest{}, ErrSignature
	}
	var signer epoch
	for _, k := range trust.keys {
		if k.first <= m.Sequence {
			signer = k
		}
	}
	if signer.key == nil || signer.id != m.Key || !ed25519.Verify(signer.key, raw, sig) {
		return Manifest{}, ErrSignature
	}
	encoded, err := m.Bytes()
	if err != nil || !bytes.Equal(raw, encoded) || !m.validHeader() || len(m.Programs) != len(targets) {
		return Manifest{}, ErrSignature
	}
	for i, p := range m.Programs {
		if p.Target != targets[i] || p.Name != programName(p.Target) || p.Bytes < 1 || p.Bytes > MaxBinaryBytes || !digestPattern.MatchString(p.SHA256) {
			return Manifest{}, ErrSignature
		}
	}
	return m, nil
}
