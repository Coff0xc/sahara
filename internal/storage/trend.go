package storage

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

var errBaseline = errors.New("baseline requires a complete authenticated report for the same private directories, between 1 hour and 90 days old")

type Trend struct {
	Window         int64                 `json:"window_seconds"`
	Delta          int64                 `json:"allocated_delta_bytes"`
	Domains        map[string]int64      `json:"domain_allocated_delta_bytes"`
	Volumes        map[string]Projection `json:"volumes"`
	QueueRefusals  map[string]int64      `json:"queue_refusal_increases,omitempty"`
	DaysToCapacity map[string]float64    `json:"estimated_days_to_capacity,omitempty"`
}

type Projection struct {
	Consumed int64    `json:"available_decrease_bytes"`
	Reserve  int64    `json:"reserve_bytes"`
	Days     *float64 `json:"estimated_days_to_reserve"`
	Status   string   `json:"status"`
}

// A sample authenticates both the public measurements and their private
// source. Paths and OS file identifiers never leave the local process.
func (s *scan) sampleKey() []byte {
	cfg := s.Options.Settings["state"]
	if s.Site {
		cfg = s.Options.Settings["control"]
	}
	if len(cfg.AuditKey) < 32 {
		return nil
	}
	mac := hmac.New(sha256.New, []byte(cfg.AuditKey))
	_, _ = mac.Write([]byte("sahara/storage/sample/v1\x00"))
	paths := []string{s.Root, s.BackupDir, s.replicaPath}
	if s.Site {
		for _, role := range []string{"control", "sensor", "terminal"} {
			paths = append(paths, filepath.Join(s.Root, role))
		}
	}
	for _, path := range paths {
		id := ""
		if path != "" {
			var err error
			id, err = identity(path)
			if err != nil {
				return nil
			}
		}
		_, _ = mac.Write([]byte(path + "\x00" + id + "\x00"))
	}
	return mac.Sum(nil)
}

func signSample(key []byte, r Report) (string, error) {
	r.MAC = ""
	data, err := json.Marshal(r)
	if err != nil {
		return "", errBaseline
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(data)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func (s *scan) baseline(key []byte) (Report, error) {
	dir, err := CanonicalDirectory(filepath.Dir(s.Baseline))
	if err != nil || inside(s.Root, dir) || (s.BackupDir != "" && inside(s.BackupDir, dir)) {
		return Report{}, ErrUnsafe
	}
	path := filepath.Join(dir, filepath.Base(s.Baseline))
	const maxSize = 256 << 10
	info, err := privatefile.StatRegular(path)
	if err != nil || info.Size() < 1 || info.Size() > maxSize {
		return Report{}, ErrUnsafe
	}
	if _, err := allocation(path, info); err != nil {
		return Report{}, ErrUnsafe
	}
	f, err := os.Open(path)
	if err != nil {
		return Report{}, ErrUnsafe
	}
	defer f.Close()
	if current, err := f.Stat(); err != nil || !os.SameFile(info, current) {
		return Report{}, ErrUnsafe
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil || int64(len(raw)) != info.Size() || canonical.ValidateUniqueJSONKeys(raw) != nil {
		return Report{}, errBaseline
	}
	var prev Report
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&prev) != nil || !prev.Complete || prev.Format != s.Format || prev.Profile != s.Profile || prev.BackupScope != s.BackupScope || prev.ReplicaScope != s.ReplicaScope {
		return Report{}, errBaseline
	}
	mac, err := signSample(key, prev)
	elapsed := s.CheckedAt.Sub(prev.CheckedAt)
	if err != nil || !hmac.Equal([]byte(prev.MAC), []byte(mac)) || elapsed < time.Hour || elapsed > 90*24*time.Hour {
		return Report{}, errBaseline
	}
	return prev, nil
}

func (s *scan) compare() error {
	if !s.Complete {
		if s.Baseline != "" {
			s.Warnings = append(s.Warnings, "trend_requires_complete_sample")
		}
		return nil
	}
	key := s.sampleKey()
	if len(key) == 0 {
		if s.Baseline != "" {
			return errBaseline
		}
		return nil
	}
	if s.Baseline != "" {
		prev, err := s.baseline(key)
		if err != nil {
			return err
		}
		trend := &Trend{Window: int64(s.CheckedAt.Sub(prev.CheckedAt) / time.Second), Delta: s.Total.Allocated - prev.Total.Allocated, Domains: map[string]int64{}, Volumes: map[string]Projection{}}
		trend.compareDomains(prev.Domains, s.Domains)
		for _, d := range prev.Domains {
			trend.Domains[d.Role+"/"+d.Kind] -= d.Allocated
		}
		for _, d := range s.Domains {
			trend.Domains[d.Role+"/"+d.Kind] += d.Allocated
		}
		for label, free := range s.Free {
			prior := prev.Free[label]
			if prior == nil || free == nil {
				return errBaseline
			}
			var floor int64
			if label == "state" {
				role := "state"
				if s.Site {
					role = "control"
				}
				floor = int64(s.Options.Settings[role].MinimumDiskMB) << 20
			}
			trend.Volumes[label] = project(*prior-*free, *free, floor, trend.Window)
		}
		s.Trend = trend
	}
	mac, err := signSample(key, *s.Report)
	if err != nil {
		return err
	}
	s.MAC = mac
	return nil
}

func (t *Trend) compareDomains(before, after []*Domain) {
	prior := map[string]*Statistics{}
	for _, d := range before {
		prior[d.Role+"/"+d.Kind] = d.Statistics
	}
	t.QueueRefusals = map[string]int64{}
	t.DaysToCapacity = map[string]float64{}
	for _, d := range after {
		key := d.Role + "/" + d.Kind
		old, now := prior[key], d.Statistics
		if old == nil || now == nil {
			continue
		}
		if d.Kind == "http_outbox" || d.Kind == "ssh_outbox" {
			prev, current := old.Counters, now.Counters
			if current["tracked_since_unix"] > 0 && current["tracked_since_unix"] == prev["tracked_since_unix"] && current["capacity_refusals"] >= prev["capacity_refusals"] {
				t.QueueRefusals[key] = current["capacity_refusals"] - prev["capacity_refusals"]
			}
		}
		// Project only continuously retained data. Short request windows,
		// expiring objects and transient outbox depths are not trends.
		if d.Kind != "control" && d.Kind != "ai_journal" {
			continue
		}
		for _, name := range []string{"events", "agent_events", "ssh_lifecycle"} {
			b, a := old.Buckets[name], now.Buckets[name]
			if b.Capacity == nil || a.Capacity == nil || a.Remaining == nil || *b.Capacity != *a.Capacity || a.Count <= b.Count {
				continue
			}
			days := float64(*a.Remaining) / float64(a.Count-b.Count) * float64(t.Window) / 86400
			if days <= 365 {
				t.DaysToCapacity[key+"/"+name] = days
			}
		}
	}
}

// The rate is observed free-space loss for the whole volume including
// unrelated workloads. Never extrapolate from event counts or a flat rate.
func project(loss, free, reserve, seconds int64) Projection {
	p := Projection{Consumed: loss, Reserve: reserve}
	var days float64
	switch {
	case free <= reserve:
		p.Status = "at_reserve"
	case loss <= 0:
		p.Status = "no_net_consumption"
		return p
	default:
		days = float64(free-reserve) / float64(loss) * float64(seconds) / 86400
		if days > 365 {
			p.Status = "beyond_one_year"
			return p
		}
		p.Status = "linear_estimate"
	}
	p.Days = &days
	return p
}
