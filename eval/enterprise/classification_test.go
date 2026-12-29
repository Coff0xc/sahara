package main

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/federation"
)

const classificationExample = `{
  "source": "synthetic",
  "window": {
    "mapping_version": "sahara-classification-v1",
    "scope": {
      "tenant_id": "synthetic", "region_id": "apac", "site_id": "station-a",
      "owner_region": "apac", "site_lineage": "recovery-a"
    },
    "from": "2026-01-01T00:00:00Z", "until": "2026-01-01T00:01:00Z",
    "coverage": [
      {"category":"access","status":"complete"},
      {"category":"business","status":"complete"},
      {"category":"association","status":"complete"},
      {"category":"management","status":"complete"},
      {"category":"model","status":"complete"},
      {"category":"health","status":"complete"},
      {"category":"collaboration","status":"complete"}
    ]
  },
  "samples": [
    {
      "code":"interaction", "risk":"low",
      "activity": {
        "version":2, "origin":"exercise", "clock_quality":"synchronized",
        "clock_error_ms":2, "result":"success",
        "observed_at":"2026-01-01T00:00:08Z", "received_at":"2026-01-01T00:00:09Z",
        "observation":{
          "event_id":"50000000-0000-4000-8000-000000000001",
          "sensor_id":"node-01-http", "transport":"http", "target":"status", "method":"GET",
          "session_key":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
          "peer_ref":"bbbbbbbbbbbbbbbbbbbbbbbb", "signals":[]
        }
      }
    }
  ]
}`

type classificationWriteFailure struct{}

func (classificationWriteFailure) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestClassificationCLI(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 10, 0, 0, time.UTC)
	runExample := func(in string, expected int) []byte {
		t.Helper()
		var out bytes.Buffer
		if rc := runClassification(strings.NewReader(in), &out, now); rc != expected {
			t.Fatal(rc, expected)
		}
		if expected == 2 && out.Len() != 0 {
			t.Fatal("rejected input produced a partial report")
		}
		for _, secret := range []string{"50000000", "station-a", "recovery-a", "node-01", "bbbbbbbbbbbb", "aaaaaaaaaaaa", "session_key", "evidence_ref", "site_lineage"} {
			if strings.Contains(out.String(), secret) {
				t.Fatal("private field disclosed")
			}
		}
		return out.Bytes()
	}
	raw := runExample(classificationExample, 0)
	var view struct {
		Recorded, Replayed, Quarantined int
		Source                          string `json:"source"`
		Alerts                          int    `json:"verified_interaction_alerts"`
		Authorized                      bool   `json:"field_authorized"`
	}
	if json.Unmarshal(raw, &view) != nil || view.Recorded != 1 || view.Alerts != 0 || view.Authorized || view.Source != "synthetic" {
		t.Fatal("wrong rehearsal report")
	}
	if _, err := federation.ReadSignedSummaries(bytes.NewReader(append(append([]byte("["), raw...), ']'))); err == nil {
		t.Fatal("local display accepted by E16")
	}
	partial := strings.Replace(classificationExample, `"category":"health","status":"complete"`, `"category":"health","status":"failed"`, 1)
	if !bytes.Contains(runExample(partial, 1), []byte(`"status":"unknown","total":null`)) {
		t.Fatal("missing coverage reported as zero")
	}
	var batch map[string]json.RawMessage
	var items []json.RawMessage
	if json.Unmarshal([]byte(classificationExample), &batch) != nil || json.Unmarshal(batch["samples"], &items) != nil {
		t.Fatal("bad fixture")
	}
	batch["samples"], _ = json.Marshal([]json.RawMessage{items[0], items[0], bytes.ReplaceAll(items[0], []byte("GET"), []byte("HEAD"))})
	repeated, _ := json.Marshal(batch)
	if json.Unmarshal(runExample(string(repeated), 1), &view) != nil || view.Recorded != 1 || view.Replayed != 1 || view.Quarantined != 1 {
		t.Fatal("broken retry or conflict counts")
	}
	for _, pair := range [][2]string{
		{`"synthetic"`, `"site"`},
		{`"source"`, `"Source"`},
		{`"source"`, `"source":"synthetic","source"`},
		{`"risk":"low"`, `"risk":"low","authority":{}`},
		{`"origin":"exercise"`, `"origin":"interaction"`},
		{`"event_id"`, `"event_id":"bad","Event_id"`},
		{`"risk":"low"`, `"risk":"low","raw":"ignored"`},
		{`"origin":"exercise"`, `"origin":"exercise","decision_ref":"invalid"`},
	} {
		runExample(strings.Replace(classificationExample, pair[0], pair[1], 1), 2)
	}
	runExample(classificationExample+"{}", 2)
	runExample(classificationExample+strings.Repeat(" ", 1<<20), 2)
	if runClassification(strings.NewReader(classificationExample), classificationWriteFailure{}, now) != 2 {
		t.Fatal("output failure accepted")
	}
	if !bytes.Equal(raw, runExample(classificationExample, 0)) {
		t.Fatal("dirty state after failure")
	}
}
