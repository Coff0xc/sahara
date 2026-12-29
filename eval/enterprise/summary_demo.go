package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/analytics"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/federation"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/google/uuid"
)

// This fixture generator never receives production key material or reads
// operational databases. Private keys have no persistent representation.
// The operator chooses a NEW directory, never an existing trust location.
func summaryDemo(dir string, out io.Writer, now time.Time) int {
	now = now.UTC().Truncate(time.Second)
	window := federation.SummaryWindow{Tenant: "tenant-a", From: now.Add(-10 * time.Minute), Until: now.Add(-time.Minute)}
	trust := analytics.Trust{}
	var signed []federation.SignedSummary
	for i, sample := range []struct {
		home                string
		registered, healthy int
		requests, rejected  int64
	}{
		{"tenant-a/asia/site-a/local", 8, 8, 10000, 5},
		{"tenant-a/europe/site-b/europe", 8, 7, 1000, 30},
		{"tenant-a/americas/site-c/americas", 8, 6, 12, 3},
	} {
		binding, err := enterprise.ParseBinding(sample.home)
		if err != nil {
			return 2
		}
		public, secret, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return 2
		}
		stream, lineage := uuid.NewString(), uuid.NewString()
		trust[stream] = analytics.SitePin{PublicKey: hex.EncodeToString(public), Lineage: lineage, Expires: now.Add(24 * time.Hour)}
		window.Sites = append(window.Sites, federation.SummarySite{Binding: binding, Lineage: lineage, RetentionDays: 7 * (i + 1), MaxAgeSeconds: 1800})
		queue := int64(12 * i)
		summary := federation.Summary{Binding: binding, Stream: stream, From: window.From, Until: window.Until,
			Generated: now, Heartbeat: now.Add(-time.Duration(i+1) * time.Second), Revision: 1, ActualRevision: 7 - i, TargetRevision: 7,
			Registered: sample.registered, Healthy: sample.healthy, Requests: sample.requests, Rejected: sample.rejected, QueueAgeSeconds: &queue}
		item, err := summary.Sign(secret)
		clear(secret)
		if err != nil {
			return 2
		}
		signed = append(signed, item)
	}
	if _, err := federation.ReviewSummaries(window, signed, trust, now); err != nil {
		return 2
	}
	// Publish summaries before trust so a partial run cannot be activated.
	if dir == "" || privatefile.Mkdir(dir) != nil {
		return 2
	}
	for _, file := range []struct {
		name string
		data any
	}{
		{"summaries.json", signed}, {"window.json", window}, {"trust.json", trust},
	} {
		data, err := json.MarshalIndent(file.data, "", "  ")
		if err != nil || privatefile.WriteExclusive(filepath.Join(dir, file.name), append(data, '\n')) != nil {
			return 2
		}
	}
	if json.NewEncoder(out).Encode(map[string]any{"source": "synthetic", "sites": len(signed), "field_authorized": false}) != nil {
		return 2
	}
	return 0
}
