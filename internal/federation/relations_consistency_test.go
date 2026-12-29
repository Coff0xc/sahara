package federation

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"testing"
	"time"
)

// The local receiver supplies both roster and trust. The transport is a JSON
// buffer, and only a reference to the signed correction goes into A's journal.
func TestCrossSiteSummaryReconnectAndRevocation(t *testing.T) {
	f := summaryFixture(t)
	window := f.window
	window.Sites = window.Sites[:2]
	trustB := maps.Clone(f.trust)
	a, b := f.entries[0], f.entries[1]
	deliver := func(messages ...SignedSummary) []SignedSummary {
		t.Helper()
		raw, err := json.Marshal(messages)
		if err != nil {
			t.Fatal(err)
		}
		// Keep the permitted wire schema independent of the production struct.
		var payload []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatal(err)
		}
		for _, envelope := range payload {
			if len(envelope) != 3 || envelope["signature"] == nil || envelope["sha256"] == nil {
				t.Fatal("unexpected envelope fields")
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(envelope["summary"], &fields); err != nil {
				t.Fatal(err)
			}
			for field := range fields {
				switch field {
				case "tenant_id", "region_id", "site_id", "owner_region", "site_stream", "from", "until",
					"generated_at", "heartbeat_at", "revision", "previous_sha256", "actual_revision",
					"target_revision", "registered_nodes", "healthy_nodes", "requests", "rejected", "queue_age_seconds":
				default:
					t.Fatalf("unapproved field %q in transfer", field)
				}
			}
		}
		result, err := ReadSignedSummaries(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		return result
	}

	initial := deliver(a, b)
	r, err := ReviewSummaries(window, initial, trustB, f.now)
	if err != nil || len(r.Sites) != 2 || r.Sites[0].Status != "current" || r.Sites[1].Status != "current" {
		t.Fatal("initial review", r, err)
	}
	if r, err := ReviewSummaries(window, f.entries, trustB, f.now); !errors.Is(err, ErrSummary) || len(r.Sites) != 0 {
		t.Fatal("site C is signed but outside the approved roster", r, err)
	}
	grant := drillGrant()
	grant.Home = a.Summary.Binding
	grant.Confirmed, grant.Until, grant.Lease = f.now, f.now.Add(time.Hour), f.now.Add(2*time.Hour)
	journal := openDrill(t, t.TempDir(), grant, true)
	disconnected := replayStep(1, "region_lost")
	disconnected.At = f.now.Add(time.Second)
	readStep(t, journal, disconnected, "autonomous", "")
	expiry := a.Summary.Heartbeat.Add(time.Duration(window.Sites[0].MaxAgeSeconds) * time.Second)
	r, err = ReviewSummaries(window, initial, trustB, expiry)
	if err != nil || len(r.Sites) != 2 || r.Sites[0].Status != "stale" || r.Sites[0].Data != nil {
		t.Fatal("stale data exposed during the outage", r, err)
	}

	change := a.Summary
	change.Revision, change.Previous, change.Healthy = 2, a.Digest, 6
	change.Generated, change.Heartbeat = expiry.Add(time.Second), expiry
	correction, err := change.Sign(f.keys[0])
	if err != nil {
		t.Fatal(err)
	}
	queue := replayStep(2, "region_lost")
	queue.At = change.Generated
	queue.Enqueue = &OfflineItem{Sequence: 1, Kind: "summary", Digest: correction.Digest}
	if got := readStep(t, journal, queue, "autonomous", ""); got.Pending != 1 || got.Next != nil {
		t.Fatal("replay before reconciliation", got)
	}
	reconnect := gateStep(3)
	reconnect.At, reconnect.Gate.Home = expiry.Add(2*time.Second), grant.Home
	next := readStep(t, journal, reconnect, "reconciled", "").Next
	if next == nil || *next != *queue.Enqueue {
		t.Fatal("unexpected replay reference", next)
	}
	batch := deliver(correction, a, a, b)
	r, err = ReviewSummaries(window, batch, trustB, reconnect.At)
	if err != nil || len(r.Sites) != 2 || r.Corrections != 1 || r.Duplicates != 1 ||
		r.Sites[0].Data == nil || r.Sites[0].Data.Revision != 2 || r.Sites[0].Data.Healthy != 6 ||
		r.Sites[1].Status != "stale" || r.Sites[1].Data != nil {
		t.Fatal("reverse delivery changed the current revision or refreshed B", r, err)
	}
	ack := replayStep(4, "online")
	ack.At, ack.Ack = reconnect.At.Add(time.Second), next
	if got := readStep(t, journal, ack, "settling", ""); got.Pending != 0 || got.Cursor != 1 {
		t.Fatal("verified correction was not acknowledged", got)
	}

	// Receiver trust and writer revocation are separate local decisions.
	delete(trustB, a.Summary.Stream)
	revoke := gateStep(5)
	revoke.At, revoke.Gate.Home, revoke.Gate.Revocations = ack.At.Add(time.Second), grant.Home, "revoked"
	readStep(t, journal, revoke, "paused", "revoked")
	readStep(t, journal, reconnect, "paused", "revoked")
	for _, delayed := range [][]SignedSummary{batch, initial} {
		if r, err := ReviewSummaries(window, delayed, trustB, revoke.At); !errors.Is(err, ErrSummary) || len(r.Sites) != 0 {
			t.Fatal("withdrawn signer restored by a late batch", r, err)
		}
	}
}
