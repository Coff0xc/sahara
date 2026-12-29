package enterprise

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
)

func deliveryKeys(t testing.TB) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, private
}

func TestDeliveryCalendarProjectionParity(t *testing.T) {
	short, err := NewDeliveryLaboratory(1)
	if err != nil {
		t.Fatal(err)
	}
	full := short
	b := short.calendar.Binding
	full.calendar, err = CompileCalendar(b, SyntheticCalendar(b))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		got, err := short.evidence(i)
		if err != nil {
			t.Fatal(err)
		}
		want, err := full.evidence(i)
		if err != nil || len(got) != len(want) {
			t.Fatal(i, err)
		}
		for j, version := range want {
			// Different approved calendar digests change the batch and
			// previous-view pins, never any substantive observations.
			a, b := got[j].view, version.view
			a.Basis, a.Previous = b.Basis, b.Previous
			if digest(a) != digest(b) || digest(got[j].snapshot) != digest(version.snapshot) {
				t.Fatalf("calendar changed case %d view %d", i, j)
			}
		}
	}
}

func TestDeliveryMatrix(t *testing.T) {
	lab, err := NewDeliveryLaboratory(1)
	if err != nil {
		t.Fatal(err)
	}
	pub, key := deliveryKeys(t)
	rc, sign := deliveryKeys(t)
	records, err := lab.Export(key)
	if err != nil {
		t.Fatal("export", err)
	}
	unsigned, err := lab.Verify(records, pub, rc)
	if err != nil || unsigned.Pending != 5 || unsigned.Signed != 0 || unsigned.Held != 7 {
		t.Fatal("verify", err, unsigned.Pending, unsigned.Held)
	}
	signed, err := lab.Countersign(records, pub, sign)
	if err != nil {
		t.Fatal("signature", err)
	}
	report, err := lab.Verify(signed, pub, rc)
	if err != nil || report.Signed != 5 || report.Pending != 0 || report.Held != 7 || report.FieldAuthorized {
		t.Fatal("report", err)
	}
	for i, c := range report.Cases {
		if records[i].Receipt != nil || digest(c.Views) != digest(records[i].Views) {
			t.Fatal("changed original or differing view")
		}
		old, last := c.Views[0], c.Views[len(c.Views)-1]
		t.Logf("%s versions=%d prior=%s current=%s events=%d gaps=%d retry=%d business=%d receipt=%s", old.Scenario, len(c.Views), old.Conclusion, last.Conclusion, len(last.Events), len(last.Gaps), last.Replayed, last.Receipts, c.State)
		if len(c.Views) > 1 && (last.Previous != digest(old) || last.Version != 2 || last.Known <= old.Known) {
			t.Fatal("bad evidence revision")
		}
		if last.Scope != lab.calendar.Binding || last.Version != len(c.Views) {
			t.Fatal("bad binding")
		}
		switch i % 6 {
		case 0:
			if last.Receipts != 1 || c.State != "signed_synthetic" {
				t.Fatal("normal")
			}
			if i == 0 && (last.UnitCNY != 65 || last.Rows[3].Units == nil || *last.Rows[3].Units != 48 || last.Rows[4].Reserved == nil || *last.Rows[4].Reserved != 3120) {
				t.Fatal("purchase")
			}
			if i == 6 && (last.Rows[1].Manifest != "manifest.json" || last.Rows[2].RevisionSHA != last.Rows[0].RevisionSHA) {
				t.Fatal("manifest")
			}
		case 1:
			if last.Conclusion != "denied" || last.Receipts != 0 || signed[i].Receipt != nil {
				t.Fatal("denial")
			}
		case 2:
			if i == 2 {
				var retained, refreshed, withdrawn bool
				for _, row := range old.Rows {
					retained = retained || row.Units != nil && *row.Units == 48 && row.Snapshot.Minute() == 0
					withdrawn = withdrawn || row.Approval == "withdrawn"
				}
				for _, row := range last.Rows {
					refreshed = refreshed || row.Units != nil && *row.Units == 0 && row.Snapshot.Minute() == 6
				}
				if !retained || !refreshed || !withdrawn || last.Receipts != 0 || last.Conclusion != "withdrawn" {
					t.Fatal("snapshot", retained, refreshed, withdrawn)
				}
			} else if old.Receipts != 0 || old.Conclusion != "unknown" || last.Receipts != 1 || c.State != "signed_synthetic" {
				t.Fatal("late recovery")
			}
		case 3:
			if last.Receipts != 0 || len(last.Gaps) == 0 || signed[i].Receipt != nil || i == 9 && last.Conclusion != "conflicting_revision" {
				t.Fatal("conflict")
			}
		case 4:
			if old.Receipts != 1 || last.Receipts != 0 || len(old.Events) != len(last.Events)+1 || last.Conclusion != "unknown" || signed[i].Receipt != nil {
				t.Fatal("expiry")
			}
		case 5:
			if last.Replayed != 2 || last.Receipts != 1 || c.State != "signed_synthetic" {
				t.Fatal("retry")
			}
		}
	}
	again, err := lab.Countersign(signed, pub, sign)
	if err != nil || digest(again) != digest(signed) {
		t.Fatal("receipt replay")
	}
}
