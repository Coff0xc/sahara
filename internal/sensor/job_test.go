package sensor

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestDeviceHandoffDescriptions(t *testing.T) {
	v := &Runtime{}
	for _, tc := range []struct{ kind, language, next, receipt string }{
		{"artifact", "en", "replica maintenance queue", "replica review receipt"},
		{"dataset", "zh-CN", "replica maintenance queue", "replica review receipt"},
		{"purchase_order", "zh-CN", "核对预算分配", "采购复核回执"},
		{"shipment_batch", "en", "inspect packing list", "dispatch receipt"},
		{"training_plan", "zh-CN", "核对课程容量", "培训复核回执"},
		{"maintenance_order", "en", "inspection order", "inspection handoff receipt"},
		{"maintenance_order", "zh-CN", "检修单", "交接回执"},
	} {
		record := map[string]any{}
		if tc.kind == "maintenance_order" {
			record["maintenance"] = map[string]any{}
		}
		body, err := json.Marshal(map[string]any{"object": map[string]any{"kind": tc.kind, "business": map[string]any{"language": tc.language, "record": record}}, "handoff": map[string]any{}})
		if err != nil {
			t.Fatal(err)
		}
		for transport, want := range map[string]string{"http": tc.next, "ssh": tc.receipt} {
			text := v.DescribeWorkflowReply(string(body), transport)
			var response struct{ Handoff struct{ Description string } }
			if json.Unmarshal([]byte(text), &response) != nil || !strings.Contains(response.Handoff.Description, want) {
				t.Fatalf("unexpected %s %s guidance", tc.kind, transport)
			}
		}
	}
}

func TestJobCookieScope(t *testing.T) {
	v := &Runtime{}
	v.Config.SensorID = "demo-http"
	v.Config.PrivacyKey = "local-only-test"
	now := time.Now()
	peer := "192.0.2.1"
	session, cookie, _ := v.jobSession(peer, "", true, now, 7)
	check := func(addr, c string, at time.Time, want string) {
		t.Helper()
		if got, _, _ := v.jobSession(addr, c, false, at, 7); got != want {
			t.Fatal("unexpected cookie acceptance")
		}
	}
	if session == "" {
		t.Fatal("missing session")
	}
	check(peer, cookie, now, session)
	check(peer, cookie+"1", now, "")
	check("192.0.2.2", cookie, now, "")
	check(peer, cookie, now.Add(900*time.Second), "")
	if _, _, reason := v.jobSession(peer, cookie, false, now, 8); reason != "policy_changed" {
		t.Fatalf("policy change: %s", reason)
	}
	if _, _, reason := v.jobSession(peer, cookie, false, now.Add(900*time.Second), 7); reason != "expired" {
		t.Fatalf("expiry: %s", reason)
	}
	v.Config.SensorID = "demo2-http"
	check(peer, cookie, now, "")
}
