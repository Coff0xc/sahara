package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/federation"
)

func TestOfflineCLI(t *testing.T) {
	raw, err := os.ReadFile("offline.synthetic.json")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	var out bytes.Buffer
	if code := runOffline(bytes.NewReader(raw), &out, now); code != 0 {
		t.Fatal(code, out.String())
	}
	var r struct {
		Simulated  bool                       `json:"simulated_time"`
		Authorized bool                       `json:"field_authorized"`
		Timeline   []federation.OfflineResult `json:"timeline"`
	}
	if json.Unmarshal(out.Bytes(), &r) != nil || !r.Simulated || r.Authorized || len(r.Timeline) != 9 {
		t.Fatal("invalid drill report")
	}
	steps := r.Timeline
	if steps[2].At.Sub(steps[0].At) != 24*time.Hour || !steps[2].Alerts || !steps[1].Restart || !steps[5].Restart ||
		steps[6].Phase != "duplicate_ack" || steps[8].Phase != "review_only" || steps[8].Cursor != 2 || steps[8].Pending != 0 {
		t.Fatal(steps)
	}
	if code := runOffline(bytes.NewReader(raw), stoppedOutput{}, now); code != 2 {
		t.Fatal(code)
	}
	for _, change := range [][2]string{
		{`"synthetic"`, `"production"`},
		{`"queue_capacity": 20`, `"queue_capacity": 0`},
		{`"queue_capacity": 20`, `"queue_capacity": 20, "file": "unknown"`},
		{`"queue_capacity": 20`, `"queue_capacity": 20, "QUEUE_CAPACITY": 20`},
		{`"hq_lost"`, `"not_known"`},
	} {
		if code := runOffline(strings.NewReader(strings.Replace(string(raw), change[0], change[1], 1)), io.Discard, now); code != 2 {
			t.Fatal(change, code)
		}
	}
	paused := strings.Replace(string(raw), `"hq_lost"`, `"hq_lost","emergency_stop":true`, 1)
	if code := runOffline(strings.NewReader(paused), io.Discard, now); code != 1 {
		t.Fatal(code)
	}
	local, err := federation.DecodeOffline(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	region, err := os.ReadFile("region.synthetic.json")
	if err != nil {
		t.Fatal(err)
	}
	f, err := federation.Decode(bytes.NewReader(region))
	if err != nil {
		t.Fatal(err)
	}
	report, err := f.Review(now)
	if err != nil || report.Digest != local.Grant.Baseline || f.Local.Sites[0].Binding != local.Grant.Home {
		t.Fatal("different E14 baseline", err)
	}
}
