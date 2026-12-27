package fleet

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/testutil"
)

func TestFleetBundle(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	ca, cert := testutil.FleetTLS(t, now)
	key, recipient, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	other, _, _ := GenerateKey()
	evidence, _ := fernet.GenerateKey()
	random := func(n int) []byte { x := make([]byte, n); rand.Read(x); return x }
	b := Bundle{ID: "node-a", Origin: "https://127.0.0.1:9443", BatchID: hex.EncodeToString(random(16)), Created: now.Unix(), Expires: now.Add(time.Hour).Unix(), Recipient: recipient, CA: ca,
		SensorToken: base64.RawURLEncoding.EncodeToString(random(48)), PrivacyKey: base64.RawURLEncoding.EncodeToString(random(48)), CorrelationKey: hex.EncodeToString(random(32)), EvidenceKey: evidence, PersonaSeed: hex.EncodeToString(random(32))}
	data, err := Seal(b)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{b.SensorToken, b.PrivacyKey, b.CorrelationKey, b.EvidenceKey, b.PersonaSeed, key} {
		if bytes.Contains(data, []byte(part)) {
			t.Fatal("plain field in device file")
		}
	}
	h := SHA256(data)
	result, err := Open(data, key, strings.ToUpper(h), b.ID, b.Origin, now)
	if err != nil || result.SensorToken != b.SensorToken || result.EvidenceKey != b.EvidenceKey || !bytes.Equal(result.CA, ca) {
		t.Fatal("round trip", err)
	}
	corrupt := bytes.Clone(data)
	corrupt[len(corrupt)-1] ^= 1
	for _, attempt := range []struct {
		raw              []byte
		k, hash, id, url string
		when             time.Time
	}{
		{data, other, h, b.ID, b.Origin, now},
		{data, key, h, "node-b", b.Origin, now},
		{data, key, h, b.ID, "https://localhost", now},
		{data, key, h, b.ID, b.Origin, now.Add(-time.Second)},
		{data, key, h, b.ID, b.Origin, now.Add(time.Hour)},
		{data, key, SHA256(nil), b.ID, b.Origin, now},
		{corrupt, key, SHA256(corrupt), b.ID, b.Origin, now},
		{data[:len(data)-2], key, SHA256(data[:len(data)-2]), b.ID, b.Origin, now},
	} {
		v, err := Open(attempt.raw, attempt.k, attempt.hash, attempt.id, attempt.url, attempt.when)
		if err != ErrBundle || v.SensorToken != "" {
			t.Fatal("invalid device import accepted")
		}
	}
	for _, bad := range [][]byte{nil, append([]byte("extra\n"), ca...), append(bytes.Clone(ca), ca...), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]})} {
		if CheckCA(bad, now) == nil {
			t.Fatal("invalid root")
		}
	}
	if CheckCA(ca, now.Add(48*time.Hour)) == nil {
		t.Fatal("expired root")
	}
	b.PrivacyKey = b.SensorToken
	if _, err := Seal(b); err == nil {
		t.Fatal("identical keys")
	}
}

func TestFleetPlan(t *testing.T) {
	for _, origin := range []string{"https://hub.example.invalid", "https://127.0.0.1:9443", "https://[::1]", "https://localhost"} {
		if !ValidOrigin(origin) {
			t.Error(origin)
		}
	}
	for _, origin := range []string{"http://127.0.0.1", "https://u@hub", "https://hub:0", "https://[hub]", "https://127.1", "https://hub:99999", "https://hub/", "https://hub?", "https://hub#", "https://hub\\n", "https://[::]", "https://a..b", "https://-a", "https://hub:", "https://0.0.0.0", "https://HUB"} {
		if ValidOrigin(origin) {
			t.Errorf("accepted %s", origin)
		}
	}
	now := time.Now()
	ca, _ := testutil.FleetTLS(t, now)
	_, a, _ := GenerateKey()
	_, b, _ := GenerateKey()
	p := Plan{Format: PlanFormat, Origin: "https://localhost", CA: ca, Minutes: 1440, Nodes: []Target{{"edge1", "一号", a}, {"edge2", "二号", b}}}
	if err := p.Validate(now); err != nil {
		t.Fatal(err)
	}
	for _, target := range []Target{{"edge1", "other", b}, {"edge2", "other", a}, {"edge2", "bad\nlabel", b}, {"edge2", "bad\u202elabel", b}, {"edge2", "other", "bad"}} {
		p.Nodes[1] = target
		if p.Validate(now) == nil {
			t.Fatal("ambiguous inventory")
		}
	}
}
