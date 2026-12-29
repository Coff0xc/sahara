package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

func fairPrivate(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "queue")
	if err := privatefile.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestFairnessCLIExercise(t *testing.T) {
	dir := fairPrivate(t)
	var out bytes.Buffer
	now := time.Now().UTC()
	exercise := func() int {
		out.Reset()
		return runFairness([]string{dir}, strings.NewReader(`{"source":"synthetic","action":"exercise"}`), &out, now)
	}
	var got struct {
		Result   enterprise.FairExercise `json:"result"`
		External bool                    `json:"external_model"`
		Field    bool                    `json:"field_authorized"`
		Human    bool                    `json:"human_acceptance"`
	}
	if code := exercise(); code != 0 || json.Unmarshal(out.Bytes(), &got) != nil || got.External || got.Field || got.Human {
		t.Fatal(code, out.String())
	}
	x := got.Result
	if !x.Met || x.Invocations != 8160 || x.DrainSeconds == nil || *x.DrainSeconds != 480 || len(x.End.Rules) != 8 || x.End.Events != 1020 || x.End.Round != 192 {
		t.Fatal(x)
	}
	for i, r := range x.End.Rules {
		s, b := x.Steady.Rules[i], x.Burst.Rules[i]
		if s.WaitP95 == nil || *s.WaitP95 != 10000 || s.Completed != 600 || b.Waiting != 48 || b.Input != 720 ||
			r.Unreviewed != 0 || r.Skipped != 0 || r.Completed != 1020 || r.Input != 1020 || r.Reservations != 1020 ||
			r.Decisions["review_automation"] != 1020 || r.Through != 1020 {
			t.Fatal(s, b, r)
		}
		t.Logf("slot=%d steady=%d p95_ms=%d burst_input=%d waiting=%d final=%d reservations=%d skipped=%d failed=%d",
			r.Slot, s.Completed, *s.WaitP95, b.Input, b.Waiting, r.Completed, r.Reservations, r.Skipped, r.Failed)
	}
	t.Logf("clock=%s drain_seconds=%d wall_ms=%d local_calls=%d", x.Clock, *x.DrainSeconds, x.ElapsedMS, x.Invocations)
	if exercise() != 2 {
		t.Fatal("reused a populated exercise database")
	}
}

func TestFairnessCLIRequests(t *testing.T) {
	dir := fairPrivate(t)
	now := time.Now().UTC()
	var out bytes.Buffer
	run := func(body string, want int) {
		t.Helper()
		out.Reset()
		code := runFairness([]string{dir}, strings.NewReader(body), &out, now)
		if code != want {
			t.Fatalf("got %d want %d, output %s", code, want, out.String())
		}
	}
	const scope = `"scope":{"tenant_id":"synthetic","region_id":"asia","site_id":"site-a","owner_region":"local","site_lineage":"synthetic-queue"}`
	const prefix = `{"source":"synthetic",` + scope + `,"action":`
	init := prefix + `"init","limits":{"jobs":3,"selector_calls":2,"round_ms":300,"timeout_ms":100}}`
	run(prefix+`"status"}`, 2)
	for _, bad := range []string{
		strings.Replace(init, `"source"`, `"Source"`, 1),
		strings.Replace(init, `"selector_calls":2,`, "", 1),
		strings.Replace(init, `"jobs"`, `"jobs":2,"jobs"`, 1),
		strings.Replace(init, "synthetic", "real", 1),
		strings.Replace(init, `"jobs":3`, `"jobs":null`, 1),
		init + `{}`,
		prefix + `"status","rule":null}`,
		prefix + `"exercise"}`,
	} {
		run(bad, 2)
	}
	run(init, 0)
	run(init, 2)
	run(prefix+`"change","mode":"resume","rule":{"slot":1,"version":1,"category":"access","quota":3,"daily_selector_limit":2}}`, 0)
	run(prefix+`"ingest"}`, 2)
	run(prefix+`"tick"}`, 0)
	run(prefix+`"status"}`, 0)
	if !strings.Contains(out.String(), `"round":1`) {
		t.Fatal(out.String())
	}
	run(strings.Replace(prefix, "synthetic-queue", "synthetic-other", 1)+`"status"}`, 2)
	run(prefix+`"status","mode":"resume"}`, 2)
	run(prefix+`"resolve","resolution":{"slot":1,"version":1,"seq":1,"decision":"review_automation","note":"synthetic-done"}}`, 2)
}
