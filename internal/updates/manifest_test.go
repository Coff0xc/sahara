package updates

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestOfflineTrustAndEpochs(t *testing.T) {
	key, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		t.Fatal(err)
	}
	entry := map[string]any{"first_sequence": 3, "spki_der": der}
	for _, keys := range []any{[]any{}, []any{entry, entry}, []any{map[string]any{"first_sequence": 0, "spki_der": der}}, []any{map[string]any{"first_sequence": 5, "spki_der": key}},
		[]any{map[string]any{"first_sequence": 5, "First_sequence": 3, "spki_der": der}}} {
		raw, err := json.Marshal(map[string]any{"format": "sahara-update-trust-v1", "keys": keys})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ReadTrust(raw, Digest(raw)); err == nil {
			t.Fatalf("invalid trust file accepted")
		}
	}
	doc, _ := json.Marshal(map[string]any{"format": "sahara-update-trust-v1", "keys": []any{entry}})
	trust, err := ReadTrust(doc, Digest(doc))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	m := Manifest{Format: manifestFormat, Version: "2.14.0", Schema: 23, Sequence: 3, Key: Digest(der), Issued: now, Expires: now.Add(time.Hour),
		Commit: strings.Repeat("a", 40), Provenance: Digest(doc), Sums: Digest(doc)}
	if !m.validHeader() || m.Current(trust, "2.14.0-dev", 23, now) != nil {
		t.Fatal("stable upgrade from dev rejected")
	}
	for _, v := range []string{"2.14.0", "2.14.1", "2.015.0", "3.0.0", "2.14.0-rc1"} {
		if m.Current(trust, v, 23, now) == nil {
			t.Fatalf("invalid current %s accepted", v)
		}
	}
	if m.Current(trust, "2.13.9", 22, now) == nil || m.Current(trust, "2.13.9", 23, m.Expires) == nil {
		t.Fatal("incompatible or expired update")
	}
	m.Sequence = 2
	if m.Current(trust, "2.13.9", 23, now) == nil {
		t.Fatal("pre-rotation sequence")
	}
	m.Expires = now.Add(maxLifetime + time.Second)
	if m.validHeader() {
		t.Fatal("long-lived update")
	}
	for _, v := range []string{"2.01.0", "2.9", "2.15.0-dev", "3.0.0+1", "999999999999999999999.0.0", "2.-1.0"} {
		if _, ok := version(v); ok {
			t.Fatalf("accepted unstable version %s", v)
		}
	}
}
