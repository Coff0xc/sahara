package study

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParticipantBriefingDoesNotExposeAssignments(t *testing.T) {
	plan, err := NewPlan(strings.Repeat("a", 40), "artifact-search", "loopback", 73)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Cells) != 48 || plan.Cells[0].Target != 30 {
		t.Fatal("unexpected exploration design")
	}
	session := strings.Repeat("1", 32)
	for _, fixture := range []struct {
		cell, start, locale string
	}{
		{"cross-01", "http://127.0.0.1:18080/", "en"},
		{"single-03", "ssh://[::1]:12222", "zh-CN"},
		{"static-07", "http://127.0.0.1:18080/mcp", "en"},
	} {
		packet, err := plan.ParticipantPacket(fixture.cell, session, fixture.start)
		if err != nil || packet.Language != fixture.locale || packet.Session != session {
			t.Fatalf("invalid packet: %+v %v", packet, err)
		}
		raw, err := json.Marshal(packet)
		if err != nil {
			t.Fatal(err)
		}
		for _, forbidden := range []string{fixture.cell, plan.Build, "artifact-search", "receipt", "工单", "候选"} {
			if strings.Contains(string(raw), forbidden) {
				t.Fatalf("participant packet leaked %q", forbidden)
			}
		}
	}
	for _, start := range []string{"https://example.org/", "https://localhost/", "http://127.0.0.1/?hint=x",
		"http://user@127.0.0.1/", "http://127.0.0.1/api/v2/exports", "http://127.0.0.1/#hint"} {
		if _, err := plan.ParticipantPacket("cross-01", session, start); err == nil {
			t.Fatalf("unsafe or non-neutral entry accepted: %s", start)
		}
	}
}

func TestInventoryRetainsFailuresWithoutInflatingSupport(t *testing.T) {
	plan, err := NewPlan(strings.Repeat("a", 40), "artifact-search", "loopback", 5)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := plan.Digest()
	if err != nil {
		t.Fatal(err)
	}
	candidate := Observation{Session: strings.Repeat("1", 32), Cell: "cross-04", PlanDigest: digest,
		Source: "observed", Unit: strings.Repeat("a", 32), Eligibility: "eligible", Exit: "user_stop",
		ElapsedMS: 310, Environment: "loopback", Template: "artifact-search"}
	if err := ValidateObservations(plan, []Observation{candidate}); err == nil {
		t.Fatal("human session accepted without consent record")
	}
	candidate.Consent = true
	repeat := candidate
	repeat.Session, repeat.RepeatOf, repeat.Exit = strings.Repeat("2", 32), candidate.Session, "success"
	fixture := candidate
	fixture.Session, fixture.Unit, fixture.Source, fixture.Exit = strings.Repeat("3", 32), strings.Repeat("b", 32), "synthetic", "timeout"
	rows, err := InventoryFor(plan, []Observation{candidate, repeat, fixture})
	if err != nil {
		t.Fatal(err)
	}
	current := rows[11]
	if current.Cell.ID != candidate.Cell || current.Retained != 3 || current.Independent != 1 ||
		current.Repeated != 1 || current.Synthetic != 1 || current.ExitCounts["timeout"] != 1 ||
		current.ExitCounts["user_stop"] != 1 || !current.BelowTarget {
		t.Fatalf("inventory %+v", current)
	}
	repeat.RepeatOf = ""
	if err := ValidateObservations(plan, []Observation{candidate, repeat}); err == nil {
		t.Fatal("unmarked repeat affected independent support")
	}
	for _, raw := range []string{" ", "{\"session\":1,\"session\":2}", "{} {}", "{\"extra\":0}"} {
		if _, err := ReadRows[Observation](strings.NewReader(raw)); err == nil {
			t.Fatalf("invalid rows accepted: %s", raw)
		}
	}
}
