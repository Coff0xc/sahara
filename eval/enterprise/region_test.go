package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/federation"
)

func TestRegionCLI(t *testing.T) {
	raw, err := os.ReadFile("region.synthetic.json")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 29, 7, 0, 0, 0, time.UTC)
	var out bytes.Buffer
	if code := runRegion(bytes.NewReader(raw), &out, now); code != 0 {
		t.Fatal(code)
	}
	var report federation.Report
	if json.Unmarshal(out.Bytes(), &report) != nil || report.Authorized || report.Status != "review" || report.Untargeted == nil || *report.Untargeted != 1 ||
		len(report.Decisions) != 2 || report.Decisions[0].Site != "site-1" || report.Decisions[0].Operation == "" || report.Decisions[1].Operation != "" {
		t.Fatal(report)
	}
	if code := runRegion(bytes.NewReader(raw), stoppedOutput{}, now); code != 2 {
		t.Fatal(code)
	}
	for _, s := range []string{
		"", string(raw) + "{}", strings.Replace(string(raw), `"paused": false`, `"paused": true, "paused": false`, 1),
		strings.Replace(string(raw), `"paused": false`, `"PAUSED": true, "paused": false`, 1),
		strings.Replace(string(raw), `"paused": false`, `"paused": null`, 1),
		strings.Replace(string(raw), `"paused": false,`, "", 1),
		strings.Replace(string(raw), `"paused": false`, `"paused": false, "token":"blocked"`, 1),
	} {
		out.Reset()
		if code := runRegion(strings.NewReader(s), &out, now); code != 2 || out.Len() != 0 {
			t.Fatal("invalid regional document returned a report", code)
		}
	}
	if code := runRegion(bytes.NewReader(raw), io.Discard, now.AddDate(12, 0, 0)); code != 1 {
		t.Fatal(code)
	}
}

func TestRegionSyntheticPlanDigests(t *testing.T) {
	plans, err := os.ReadFile("plan.synthetic.json")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("region.synthetic.json")
	if err != nil {
		t.Fatal(err)
	}
	v, err := federation.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 29, 7, 0, 0, 0, time.UTC)
	for _, site := range v.Local.Sites {
		var replay enterprise.PlanReplay
		body := bytes.ReplaceAll(plans, []byte("site-1"), []byte(site.Site))
		if err = enterprise.Decode(bytes.NewReader(body), &replay); err != nil {
			t.Fatal(err)
		}
		got, err := enterprise.CompilePlan(replay.Request, replay.Directory, enterprise.LocalResources{CPUs: 4, FreeMiB: 4096, DiskFloorMiB: 64}, now)
		if err != nil || !got.ValidFor(replay.Directory) || got.Binding != site.Binding || got.Plan != site.Current || got.PlanDigest != site.Approved {
			t.Fatal(site.Site, got.PlanDigest, got.Blockers, err)
		}
	}
}
