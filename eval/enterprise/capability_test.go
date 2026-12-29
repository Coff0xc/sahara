package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/swarm"
)

func TestCapabilityInventory(t *testing.T) {
	c := buildCapabilityCatalog(swarm.Catalog)
	if !c.Baseline || len(c.Rows) != 1045 || c.Rendered != 6270 || c.GroupCount != 90 || c.VerifiedClients != 0 || len(c.Operations) != 9 {
		t.Fatal(c.Baseline, len(c.Rows), c.Rendered, c.GroupCount, c.Failures)
	}
	shared, receipts := 0, 0
	for _, row := range c.Rows {
		if row.Snapshot != "verified_local" || row.Client != "unverified" || row.Version != nil {
			t.Fatal(row)
		}
		if row.Shared != "unverified" {
			shared++
		}
		if row.Receipt != "unverified" {
			receipts++
		}
	}
	if shared != 5 || receipts != 1 {
		t.Fatal(shared, receipts)
	}
	t.Log("groups", c.GroupCount, "items", len(c.Rows), "localized", c.Rendered, "conditional shared", shared, "receipt", receipts, "pinned", c.Digest)
	rows := slices.Clone(swarm.Catalog)
	slices.Reverse(rows)
	if buildCapabilityCatalog(rows).Digest != c.Digest {
		t.Fatal("unstable order")
	}
	rows[0].Path = rows[1].Path
	if bad := buildCapabilityCatalog(rows); bad.Baseline || len(bad.Failures) != 2 || bad.Digest == c.Digest {
		t.Fatal("ambiguous path not downgraded")
	}
	if buildCapabilityCatalog(rows[1:]).Baseline {
		t.Fatal("missing resource")
	}
}

func TestCapabilityCLI(t *testing.T) {
	run := func(cmd any, expected int) []byte {
		t.Helper()
		raw, _ := json.Marshal(cmd)
		var out bytes.Buffer
		if rc := runCapability(bytes.NewReader(raw), &out, time.Now()); rc != expected || expected == 2 && out.Len() != 0 {
			t.Fatal(rc, expected, out.Len())
		}
		return out.Bytes()
	}
	var c capabilityCatalog
	if json.Unmarshal(run(capabilityRequest{Source: "synthetic", Mode: "catalog"}, 0), &c) != nil || len(c.Cases) != 12 || !c.Baseline {
		t.Fatal("inventory")
	}
	run(capabilityRequest{Source: "synthetic", Mode: "catalog", Catalog: strings.Repeat("f", 64)}, 1)
	var key struct {
		Frame enterprise.CapabilityFrame `json:"frame"`
		Pin   string                     `json:"frame_sha256"`
	}
	if json.Unmarshal(run(capabilityRequest{Source: "synthetic", Mode: "prepare", Catalog: c.Digest, PerLine: 30}, 0), &key) != nil || key.Frame.Verify(c.Digest, key.Pin) != nil {
		t.Fatal("freeze")
	}
	req := capabilityRequest{Source: "synthetic", Mode: "sheet", Catalog: c.Digest, Frame: &key.Frame, Pin: key.Pin, Slot: 1}
	raw := run(req, 0)
	if bytes.Contains(raw, []byte("reference")) || bytes.Contains(raw, []byte("template")) || bytes.Contains(raw, []byte("frame")) {
		t.Fatal("sheet")
	}
	// Explicitly empty votes must produce an incomplete report, not 60 reviews.
	out := run(map[string]any{"source": "synthetic", "mode": "score", "catalog_sha256": c.Digest, "frame": key.Frame, "frame_sha256": key.Pin, "votes": []any{}}, 0)
	if !bytes.Contains(out, []byte(`"accuracy_decided":null`)) || !bytes.Contains(out, []byte(`"missing":30`)) {
		t.Fatal("imputed ratings")
	}
	req.Slot = 2
	req.Pin = strings.Repeat("0", 64)
	run(req, 2)
	run(map[string]any{"mode": "catalog", "source": "production"}, 2)
	run(map[string]any{"mode": "catalog", "source": "synthetic", "url": "https://example.invalid"}, 2)
}

func BenchmarkCapabilityInventory(b *testing.B) {
	b.ReportAllocs()
	for range b.N {
		if !buildCapabilityCatalog(swarm.Catalog).Baseline {
			b.Fatal("catalog")
		}
	}
}
