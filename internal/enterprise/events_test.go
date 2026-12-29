package enterprise

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/google/uuid"
)

func eventFixture() (EventScope, EventInput, EventAuthority) {
	scope := EventScope{Binding: Binding{"synthetic", "apac", "site-one", "owner"}, Lineage: "recovery-a"}
	offset := int64(4)
	obs := model.Observation{EventID: uuid.New(), SensorID: "node-01-http", SessionKey: strings.Repeat("a", 64),
		PeerRef: strings.Repeat("b", 24), Target: "status", Method: "GET", Transport: "http",
		Signals: []model.Signal{model.SignalScanner}, Evidence: "synthetic-sealed-only"}
	e := EventInput{Version: 2, Origin: "interaction", Observed: time.Unix(101, 0).UTC(), Received: time.Unix(102, 0).UTC(),
		Clock: "synchronized", ErrorMS: &offset, ObjectRevision: 3, Result: "denied", Observation: obs}
	dir := Directory{Binding: scope.Binding, Revision: 1, Nodes: []DirectoryNode{{
		Assignment: Assignment{Node: "node-01", Generation: 2, Zone: "dmz"},
	}}}
	a := EventAuthority{Directory: dir, Node: "node-01", Generation: 2, Origin: e.Origin, SourceRef: strings.Repeat("c", 32), AlertID: uuid.NewString()}
	return scope, e, a
}

func TestEventLegacyAndActivity(t *testing.T) {
	s, e, auth := eventFixture()
	legacy, _ := json.Marshal(e.Observation)
	original := bytes.Clone(legacy)
	l := NewEventLedger(20)
	r, err := l.Replay(s, legacy)
	if err != nil || r.Event.Version != 2 || r.Event.Origin != "unknown" || r.Event.Generation != 0 || r.Event.Node != "" ||
		!r.Event.Observed.IsZero() || !r.Event.Received.IsZero() || r.Event.EvidenceRef != "" || r.Event.Clock != "unknown" ||
		r.Event.Result != "unknown" || r.Event.Action != "status" || !bytes.Equal(original, legacy) {
		t.Fatal(r, err)
	}
	canon, err := canonical.Marshal(e.Observation)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(canon)
	if r.Event.Fingerprint != hex.EncodeToString(hash[:]) {
		t.Fatal("incompatible fingerprint")
	}
	if d, err := l.Replay(s, canon); err != nil || d.Status != "replayed" {
		t.Fatal(d, err)
	}
	raw, _ := json.Marshal(r)
	for _, v := range []string{e.Observation.PeerRef, e.Observation.SessionKey, e.Observation.Evidence, "observed_at", "received_at", "sensor_id"} {
		if bytes.Contains(raw, []byte(v)) {
			t.Fatal("unexpected raw field")
		}
	}
	for _, origin := range []string{"operations", "test", "generation", "exercise", "inspection", "unknown"} {
		e.Origin, auth.Origin = origin, origin
		e.Observation.EventID = uuid.New()
		encoded, _ := json.Marshal(e)
		if got, err := l.Replay(s, encoded); err != nil || got.Event.Origin != origin || got.Event.Node != "" || got.Status != "accepted" {
			t.Fatal(got, err)
		}
		e.Observation.EventID = uuid.New()
		if got, err := l.RecordVerified(s, e, auth); err != nil || got.Event.Origin != origin || got.Event.EvidenceRef != got.Event.ID {
			t.Fatal(got, err)
		}
	}
	if counts := l.Counts(); counts.Accepted != 13 || counts.Replayed != 1 || counts.Visitors != 0 || counts.Alerts != 0 || counts.Origins["unknown"] != 3 {
		t.Fatal(counts)
	}
}

func TestEventReplayIsolationAndRecovery(t *testing.T) {
	s, e, auth := eventFixture()
	l := NewEventLedger(5)
	first, err := l.RecordVerified(s, e, auth)
	if err != nil || first.Event.EvidenceRef != e.Observation.EventID.String() || first.Event.DecisionRef != auth.AlertID ||
		first.Event.Zone != "dmz" || first.Event.Node != auth.Node || first.Event.Generation != auth.Generation || first.Event.ObjectRevision != 3 {
		t.Fatal(first, err)
	}
	*first.Event.ErrorMS = 600
	e.Received = e.Received.Add(3 * time.Hour)
	moved := s
	moved.Residency = "different"
	different := auth
	different.Directory.Binding = moved.Binding
	if got, err := l.RecordVerified(moved, e, different); !errors.Is(err, ErrScope) || got.Event.ID != "" {
		t.Fatal("scope change exposed a receipt", got, err)
	}
	originalAlert := auth.AlertID
	auth.AlertID = uuid.NewString()
	retry, err := l.RecordVerified(s, e, auth)
	if err != nil || retry.Status != "replayed" || retry.Event.Received.Unix() != 102 || *retry.Event.ErrorMS != 4 || retry.Event.DecisionRef != originalAlert {
		t.Fatal(retry, err)
	}
	auth.AlertID = originalAlert
	conflict := e
	conflict.Observation.Target = "config"
	got, err := l.RecordVerified(s, conflict, auth)
	if err != nil || got.Status != "quarantined" || got.ContentDigest != first.ContentDigest || got.RejectedDigest == first.ContentDigest || got.Event.Action != "status" {
		t.Fatal(got, err)
	}
	conflict = e
	conflict.Origin, auth.Origin = "test", "test"
	if got, err = l.RecordVerified(s, conflict, auth); err != nil || got.Status != "quarantined" {
		t.Fatal(got, err)
	}
	auth.Origin = e.Origin
	if got, err = l.RecordVerified(s, e, auth); err != nil || got.Status != "replayed" || got.Event.Received.Unix() != 102 {
		t.Fatal(got, err)
	}
	for _, other := range []EventScope{
		{Binding: Binding{"synthetic", "apac", "site-two", "owner"}, Lineage: s.Lineage},
		{Binding: Binding{"other", "apac", "site-one", "owner"}, Lineage: s.Lineage},
		{Binding: s.Binding, Lineage: "recovery-b"},
	} {
		alt := auth
		alt.Directory.Binding = other.Binding
		got, err = l.RecordVerified(other, e, alt)
		if err != nil || got.Status != "accepted" {
			t.Fatal(got, err)
		}
	}
	e.Observation.EventID = uuid.New()
	if got, err = l.RecordVerified(s, e, auth); err != nil || got.Status != "accepted" {
		t.Fatal(got, err)
	}
	counts := l.Counts()
	if counts.Accepted != 5 || counts.Visitors != 4 || counts.Alerts != 4 || counts.Replayed != 2 || counts.Quarantined != 2 {
		t.Fatal(counts)
	}
	counts.Origins["interaction"] = 999
	if l.Counts().Origins["interaction"] != 5 {
		t.Fatal("mutable statistics")
	}
	if got, err = l.RecordVerified(s, e, auth); err != nil || got.Status != "replayed" {
		t.Fatal("replay rejected at capacity", got, err)
	}
	e.Observation.EventID = uuid.New()
	if _, err = l.RecordVerified(s, e, auth); !errors.Is(err, ErrEventLimit) {
		t.Fatal("event limit", err)
	}
}

func TestEventInvalidOrUntrusted(t *testing.T) {
	l := NewEventLedger(10)
	s, e, a := eventFixture()
	raw, _ := json.Marshal(e)
	if _, err := l.Replay(s, raw); !errors.Is(err, ErrEvent) {
		t.Fatal("self-declared interaction accepted")
	}
	e.Origin = "test"
	valid, _ := json.Marshal(e)
	for _, raw := range [][]byte{
		nil, []byte("null"), []byte("{}"), append(bytes.Clone(valid), valid...),
		bytes.ReplaceAll(valid, []byte(`"version":2`), []byte(`"version":1`)),
		bytes.ReplaceAll(valid, []byte(`"test"`), []byte(`"injected"`)),
		bytes.ReplaceAll(valid, []byte(`"test"`), []byte(`"test","origin":"test"`)),
		bytes.ReplaceAll(valid, []byte(`"test"`), []byte(`"interaction","ORIGIN":"test"`)),
		bytes.ReplaceAll(valid, []byte(`"test"`), []byte(`"test","tenant_id":"other"`)),
		bytes.ReplaceAll(valid, []byte(`"test"`), []byte(`"test","alert_id":"other"`)),
		bytes.ReplaceAll(valid, []byte(`"test"`), []byte(`"test","node_generation":1`)),
		bytes.ReplaceAll(valid, []byte(`"target":"status"`), []byte(`"Target":"other","target":"status"`)),
		bytes.ReplaceAll(valid, []byte(`"clock_error_ms":4`), []byte(`"clock_error_ms":-1`)),
		bytes.ReplaceAll(valid, []byte(`"clock_quality":"synchronized"`), []byte(`"clock_quality":"unknown"`)),
		bytes.ReplaceAll(valid, []byte(`"denied"`), []byte(`"bogus"`)),
	} {
		if _, err := l.Replay(s, raw); !errors.Is(err, ErrEvent) {
			t.Fatal("invalid event accepted", err)
		}
	}
	if _, err := l.RecordVerified(s, e, a); !errors.Is(err, ErrEvent) {
		t.Fatal("activity mismatch", err)
	}
	for _, f := range []func(*EventScope, *EventInput, *EventAuthority){
		func(s *EventScope, e *EventInput, a *EventAuthority) { s.Site = "different" },
		func(s *EventScope, e *EventInput, a *EventAuthority) { s.Lineage = "" },
		func(s *EventScope, e *EventInput, a *EventAuthority) { a.Generation = 1 },
		func(s *EventScope, e *EventInput, a *EventAuthority) { a.Directory.Nodes[0].Revoked = true },
		func(s *EventScope, e *EventInput, a *EventAuthority) { a.Directory.Nodes[0].Zone = "" },
		func(s *EventScope, e *EventInput, a *EventAuthority) { e.Observation.SensorID = "other-http" },
		func(s *EventScope, e *EventInput, a *EventAuthority) { e.Observed = time.Time{} },
		func(s *EventScope, e *EventInput, a *EventAuthority) { a.AlertID = "hidden" },
		func(s *EventScope, e *EventInput, a *EventAuthority) { a.SourceRef = "hidden" },
		func(s *EventScope, e *EventInput, a *EventAuthority) { e.Observation.Evidence = "" },
	} {
		s, e, a := eventFixture()
		f(&s, &e, &a)
		if _, err := l.RecordVerified(s, e, a); err == nil {
			t.Fatal("invalid trusted binding accepted")
		}
	}
	if counts := l.Counts(); counts.Accepted != 0 || counts.Visitors != 0 || counts.Alerts != 0 {
		t.Fatal(counts)
	}
}

func TestEventConcurrentRetry(t *testing.T) {
	l := NewEventLedger(1)
	s, e, a := eventFixture()
	var wg sync.WaitGroup
	for range 64 {
		wg.Go(func() {
			if _, err := l.RecordVerified(s, e, a); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if c := l.Counts(); c.Accepted != 1 || c.Visitors != 1 || c.Alerts != 1 || c.Replayed != 63 {
		t.Fatal(c)
	}
}

func BenchmarkEventReplay(b *testing.B) {
	s, e, _ := eventFixture()
	e.Origin = "inspection"
	raw, _ := json.Marshal(e)
	l := NewEventLedger(1)
	b.ReportAllocs()
	b.SetBytes(int64(len(raw)))
	for b.Loop() {
		if _, err := l.Replay(s, raw); err != nil {
			b.Fatal(err)
		}
	}
}
