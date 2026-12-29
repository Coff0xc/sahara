package enterprise

import (
	"crypto/ed25519"
	"encoding/json"
	"testing"

	"github.com/Coff0xc/sahara/internal/casework"
)

func TestDeliveryRecoveryAndRecomputation(t *testing.T) {
	l, err := NewDeliveryLaboratory(1)
	if err != nil {
		t.Fatal(err)
	}
	pub, key := deliveryKeys(t)
	recipient, sign := deliveryKeys(t)
	base, err := l.Export(key)
	if err != nil {
		t.Fatal(err)
	}
	current, err := l.Countersign(base, pub, sign)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(current)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Countersign(current, pub, key); err == nil {
		t.Fatal("same key separation")
	}
	if report, err := l.Verify(current, recipient, pub); err == nil || report.Signed != 0 {
		t.Fatal("issuer mismatch")
	}
	for _, tc := range []struct {
		name string
		edit func([]DeliveryRecord)
	}{
		{"receipt swapped", func(x []DeliveryRecord) { x[0].Receipt = x[5].Receipt }},
		{"incomplete countersigned", func(x []DeliveryRecord) { x[1].Receipt = x[0].Receipt }},
		{"old acceptance", func(x []DeliveryRecord) { x[8].Receipt.Version-- }},
		{"missing revision", func(x []DeliveryRecord) { x[8].Views = x[8].Views[1:] }},
		{"reordered cases", func(x []DeliveryRecord) { x[0], x[5] = x[5], x[0] }},
		{"changed original", func(x []DeliveryRecord) { x[0].Bundles[0].Snapshot.Facts[0].Received++ }},
		{"changed attachment", func(x []DeliveryRecord) { x[0].Views[0].Events = nil }},
		{"changed signature", func(x []DeliveryRecord) { x[0].Manifest.Signature = "" }},
		{"signed but incorrect", func(x []DeliveryRecord) {
			// A valid issuing signature alone cannot substitute an incorrect
			// business amount for the independently regenerated E26 projection.
			v := &x[0].Views[0]
			*v.Rows[4].Reserved++
			m, err := casework.SignManifest(deliveryInputs(x[0]), []casework.SourceRef{deliverySource(*v)}, pub, key)
			if err != nil {
				t.Fatal(err)
			}
			x[0].Manifest = m
			x[0].Receipt = nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var records []DeliveryRecord
			if json.Unmarshal(raw, &records) != nil {
				t.Fatal("reload")
			}
			tc.edit(records)
			if r, err := l.Verify(records, pub, recipient); err == nil || len(r.Cases) != 0 || r.Signed != 0 {
				t.Fatal("bad record passed")
			}
		})
	}
	var recovered []DeliveryRecord
	if json.Unmarshal(raw, &recovered) != nil {
		t.Fatal("reload")
	}
	report, err := l.Verify(recovered, pub, recipient)
	if err != nil || report.Signed != 5 || report.Held != 7 {
		t.Fatal("recovery", err)
	}
}

func TestDeliveryRegionalIsolation(t *testing.T) {
	var labs [6]DeliveryLaboratory
	var sets [6][]DeliveryRecord
	var prior [6]string
	var europeanIssuer ed25519.PublicKey
	var europeanReceiver ed25519.PrivateKey
	for i := range labs {
		l, err := NewDeliveryLaboratory(i + 1)
		if err != nil {
			t.Fatal(err)
		}
		labs[i] = l
		pub, key := deliveryKeys(t)
		rc, sign := deliveryKeys(t)
		r, err := l.Export(key)
		if err != nil {
			t.Fatal(err)
		}
		sets[i], err = l.Countersign(r, pub, sign)
		if err != nil {
			t.Fatal(err)
		}
		report, err := l.Verify(sets[i], pub, rc)
		if err != nil || report.Signed != 5 || report.Held != 7 || report.Scope != l.calendar.Binding {
			t.Fatal(i, err)
		}
		// The local trust check still binds site, even if an operator supplied
		// the sender's valid public keys to an unrelated site's verifier.
		if i > 0 {
			if _, err := labs[0].Verify(sets[i], pub, rc); err == nil {
				t.Fatal("peer substitution")
			}
		}
		if i == 2 {
			// The European copy of build-03 has received late materials,
			// but confirmation of revision two was lost.
			europeanIssuer, europeanReceiver = pub, sign
			sets[i][8].Receipt = nil
			pending, err := l.Verify(sets[i], pub, rc)
			if err != nil || pending.Pending != 1 || pending.Cases[8].Views[0].Conclusion != "unknown" {
				t.Fatal("pending European correction", err)
			}
		}
		prior[i] = digest(sets[i])
	}
	old := digest(sets[2][8].Views[0])
	corrected, err := labs[2].Countersign(sets[2], europeanIssuer, europeanReceiver)
	if err != nil {
		t.Fatal("European correction", err)
	}
	sets[2] = corrected
	result, err := labs[2].Verify(sets[2], europeanIssuer, europeanReceiver.Public().(ed25519.PublicKey))
	if err != nil || result.Signed != 5 || result.Pending != 0 || sets[2][8].Receipt == nil || sets[2][8].Receipt.Version != 2 || digest(sets[2][8].Views[0]) != old {
		t.Fatal("history changed")
	}
	for i := range sets {
		if (digest(sets[i]) != prior[i]) != (i == 2) {
			t.Fatal("unexpected cross-site change")
		}
	}
	t.Log("simulated regions=3 sites=6 cases=72 changed_sites=1 untouched_sites=5")
}

func BenchmarkDeliveryVerify(b *testing.B) {
	l, err := NewDeliveryLaboratory(1)
	if err != nil {
		b.Fatal(err)
	}
	pub, key := deliveryKeys(b)
	rc, sign := deliveryKeys(b)
	unsigned, err := l.Export(key)
	if err != nil {
		b.Fatal(err)
	}
	signed, err := l.Countersign(unsigned, pub, sign)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if r, err := l.Verify(signed, pub, rc); err != nil || r.Signed != 5 {
			b.Fatal(err)
		}
	}
}
