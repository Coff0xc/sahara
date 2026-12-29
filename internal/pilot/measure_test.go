package pilot

import "testing"

func TestPilotMeasureRedactedDailyRecords(t *testing.T) {
	p, _, observer, _ := testPlan(t)
	hash := func(s string) string { return Digest([]byte(s)) }
	p.Spec.Objectives = &Objectives{MinWritesPerSecond: 1, MaxRecoveryMS: 1000, MaxMinutes: 60, MinDrills: 1, Tenants: []Tenant{
		{p.Spec.Site, hash("s1"), hash("a1")}, {hash("site")[:32], hash("s2"), hash("a2")},
	}}
	raw, err := sign(p, observer)
	if err != nil {
		t.Fatal(err)
	}
	pin := Digest(raw)
	p, err = Open(raw, pin)
	if err != nil {
		t.Fatal(err)
	}
	start := p.Spec.Start
	row := func(id, result string) DecisionRow { return DecisionRow{hash(id), start, result} }
	d := DailyEvidence{Plan: pin, Day: 1, LoadStart: start, LoadEnd: start + 2, Writes: []DecisionRow{row("w1", "acknowledged"), row("w2", "acknowledged"), row("w3", "conflict")},
		Alerts: []DecisionRow{row("a", "effective"), row("b", "ineffective")}, Handoff: row("h", "confirmed"), Labor: []LaborRow{{hash("l"), start, start + 61}},
		Boundaries: []BoundaryRow{{row("t1", "denied"), 0, 1}, {row("t2", "allowed"), 0, 1}, {row("t3", "denied"), 1, 0}},
		Drill:      &RecoveryRows{(start + 2) * 1000, (start+2)*1000 + 730, "pass", []string{hash("w2")}}}
	m, err := d.Measure(p, pin, hash("daily"))
	if err != nil || m.Writes != 2 || *m.Conflicts != 1 || *m.Minutes != 2 || *m.Alerts != 2 || *m.Effective != 1 || len(m.Checks) != 2 || m.Checks[0].Decisions != 2 || *m.Checks[0].Crossed != 1 || m.Recovery.RecoveryMS != 730 || *m.Recovery.Recovered != 1 || m.Recovery.Acknowledged != 2 {
		t.Fatal(m, err)
	}
	for _, change := range []func(*DailyEvidence){
		func(d *DailyEvidence) { d.Plan = hash("wrong") },
		func(d *DailyEvidence) { d.Day = 2 },
		func(d *DailyEvidence) { d.Alerts = nil },
		func(d *DailyEvidence) { d.LoadEnd = d.LoadStart },
		func(d *DailyEvidence) { d.Handoff.ID = d.Writes[0].ID },
		func(d *DailyEvidence) { d.Drill.Recovered = []string{hash("w3")} },
		func(d *DailyEvidence) { d.Drill.Recovered = []string{hash("w2"), hash("w2")} },
		func(d *DailyEvidence) { d.Drill.Start-- },
	} {
		in := d
		drill := *d.Drill
		in.Drill = &drill
		change(&in)
		if _, err = in.Measure(p, pin, hash("daily")); err == nil {
			t.Fatal("accepted invalid observation")
		}
	}
}
