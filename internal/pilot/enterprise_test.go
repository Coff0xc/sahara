package pilot

import (
	"bytes"
	"errors"
	"slices"
	"testing"
	"time"
)

// Thirty modeled days in memory, never wall-clock observations or field keys.
func TestEnterpriseObservationMonth(t *testing.T) {
	p, _, obs, review := testPlan(t)
	p.Spec.Step = 300
	p.Spec.MaxDown, p.Spec.MaxUnknown, p.Spec.MaxRefused = 4, 2, 0
	raw, err := sign(p, obs)
	if err != nil {
		t.Fatal(err)
	}
	pin := Digest(raw)
	if _, err = Open(raw, pin); err != nil {
		t.Fatal(err)
	}
	approval, err := sign(Receipt{"sahara-pilot-witness-v1", pin, 0, 0, pin, p.Created, nil}, review)
	if err != nil {
		t.Fatal(err)
	}
	var entries, receipts [Days + 1][]byte
	for day := 1; day <= Days; day++ {
		d, err := ReadDay(p, pin, day, nil)
		if err != nil {
			t.Fatal(err)
		}
		head := d.Head
		for i := 0; i < p.SamplesPerDay(); i++ {
			slot := (day-1)*p.SamplesPerDay() + i
			o := fakeReading()
			if slot <= 4 {
				o.Control = "unavailable"
			}
			if slot == 5 || slot == 6 {
				o.Control = "unknown"
			}
			line := testEntry(t, p, pin, head, slot, obs, o)
			entries[day] = append(entries[day], append(line, '\n')...)
			head = Digest(line)
		}
		receipts[day], err = sign(Receipt{"sahara-pilot-witness-v1", pin, day, p.SamplesPerDay(), head, p.Spec.Start + int64(day)*DaySeconds + 300, nil}, review)
		if err != nil {
			t.Fatal(err)
		}
	}
	load := func(day int) ([]byte, []byte, error) { return entries[day], receipts[day], nil }
	start := time.Now()
	r, err := Verify(p, pin, approval, load)
	if err != nil || r.Status != "synthetic" || r.Slots != 8640 || r.Captured != 8640 || r.Missing != 0 || len(r.Days) != 30 || r.Unknown != 2 || r.Unplanned != 4 || r.MaintenanceDown != 1 || r.Refused != 0 || !slices.Contains(r.Issues, "not_field_evidence") {
		t.Fatalf("unexpected observations: %v %v", err, r.Issues)
	}
	for _, d := range r.Days {
		if !d.Witnessed || d.Captured != 288 || d.Missing != 0 {
			t.Fatal(d)
		}
	}
	t.Logf("modeled_days=%d receipts=%d captured=%d down=%d unknown=%d maintenance_down=%d status=%s verify=%s", Days, len(r.Days), r.Captured, r.Unplanned, r.Unknown, r.MaintenanceDown, r.Status, time.Since(start))
	original := receipts[30]
	receipts[30] = receipts[29]
	if _, err := Verify(p, pin, approval, load); !errors.Is(err, ErrTrust) {
		t.Fatal("receipt swap", err)
	}
	receipts[30] = nil
	r, err = Verify(p, pin, approval, load)
	if err != nil || !slices.Contains(r.Issues, "missing_day_witness") {
		t.Fatal("lost receipt", err, r.Issues)
	}
	receipts[30] = original
	first := entries[1]
	entries[1] = first[:bytes.LastIndexByte(first[:len(first)-1], '\n')+1]
	if _, err := Verify(p, pin, approval, load); !errors.Is(err, ErrTrust) {
		t.Fatal("truncated day", err)
	}
	entries[1] = first
	r, err = Verify(p, pin, approval, load)
	if err != nil || r.Captured != 8640 || r.Status != "synthetic" || slices.Contains(r.Issues, "missing_day_witness") {
		t.Fatal("restore", err)
	}
}
