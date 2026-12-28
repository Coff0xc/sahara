package app

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
)

var historyVersion = regexp.MustCompile(`^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}(-(dev|alpha|beta|rc)(\.[0-9]{1,4})?)?$`)

type historyReading struct {
	Site       siteObservation `json:"observation"`
	Version    string          `json:"control_version,omitempty"`
	Schema     int             `json:"schema,omitempty"`
	Membership string          `json:"membership_hmac,omitempty"`
	Oldest     int64           `json:"oldest_report_at,omitempty"`
	Newest     int64           `json:"newest_report_at,omitempty"`
}

// Header values are authenticated service statements, not build attestations.
// Old servers without the pair still provide useful point-in-time readings.
func (r *historyReading) version(headers http.Header, body siteObject) bool {
	v, s := headers.Values("X-Sahara-Control-Version"), headers.Values("X-Sahara-Control-Schema")
	if len(v) == 0 && len(s) == 0 {
		return true
	}
	if len(v) != 1 || len(s) != 1 || !historyVersion.MatchString(v[0]) {
		return false
	}
	schema, err := strconv.Atoi(s[0])
	if err != nil || schema < 1 || schema > 65535 || strconv.Itoa(schema) != s[0] {
		return false
	}
	if body["pilot_version"] != nil || body["pilot_schema"] != nil {
		var version string
		var number int
		if !body.read("pilot_version", &version) || !body.read("pilot_schema", &number) || version != v[0] || number != schema {
			return false
		}
	}
	r.Version, r.Schema = v[0], schema
	return true
}

// Keep a keyed roster tag only when *all* active collectors have fresh,
// internally consistent queue reports. No node identifier is persisted.
func (r *historyReading) membership(key []byte, alias string, body siteObject, center *observedCenter) {
	q := center.Readings
	if q == nil || q.Stale != 0 || q.Unknown != 0 || q.Fresh == 0 || q.Pending == nil || q.Full == nil {
		return
	}
	var readings siteObject
	var nodes map[string]siteObject
	if !body.read("readings", &readings) || !readings.read("nodes", &nodes) {
		return
	}
	type member struct {
		Registration int64
		HTTP, SSH    int64
	}
	members := make(map[string]member)
	minTime, maxTime := center.Checked+1, int64(0)
	var pending, full int64
	for id, node := range nodes {
		if _, exists := node["queues"]; !exists {
			continue
		}
		var lanes map[string]siteObject
		if !config.ValidNodeID(id) || !node.read("queues", &lanes) || len(lanes) != 2 {
			return
		}
		var m member
		if node["registration_version"] != nil && (!node.read("registration_version", &m.Registration) || m.Registration <= 0) {
			return
		}
		for name, capacity := range map[string]*int64{"http": &m.HTTP, "ssh": &m.SSH} {
			queue := lanes[name]
			var state string
			var when int64
			var usage siteObject
			if !queue.read("state", &state) || state != "fresh" || !queue.read("reported_at", &when) || when <= center.Checked-90 || when > center.Checked+1 ||
				!queue.read("usage", &usage) || !usage.read("capacity_per_lane", capacity) || *capacity < 10 || *capacity > 100000 {
				return
			}
			minTime, maxTime = min(minTime, when), max(maxTime, when)
			for _, kind := range []string{"ordinary", "lifecycle"} {
				var lane siteObject
				var depth int64
				// Match control.validQueueUsage. Existing work can exceed a
				// reduced capacity until the collector has drained the backlog.
				if !usage.read(kind, &lane) || !lane.read("depth", &depth) || depth < 0 || depth > 100000 {
					return
				}
				pending += depth
				if depth >= *capacity {
					full++
				}
			}
		}
		members[id] = m
	}
	if int64(len(members))*2 != q.Fresh || pending != *q.Pending || full != *q.Full {
		return
	}
	r.Membership = historyMAC(key, "queue-members/"+alias, members)
	r.Oldest, r.Newest = minTime, maxTime
}

func (t siteTarget) history(ctx context.Context, key []byte) historyReading {
	var reading historyReading
	valid := true
	reading.Site = t.observeHealth(ctx, func(raw []byte, center *observedCenter, h http.Header) {
		var body siteObject
		valid = json.Unmarshal(raw, &body) == nil && reading.version(h, body)
		if valid {
			reading.membership(key, t.profile.Alias, body, center)
		}
	})
	if !valid {
		return historyReading{Site: siteObservation{Alias: t.profile.Alias, Status: "unknown", Issues: []string{"invalid_response"}, ElapsedMS: reading.Site.ElapsedMS}}
	}
	return reading
}

func (r historyReading) valid(alias string, start, end int64) bool {
	o := r.Site
	if o.Alias != alias || o.ElapsedMS < 0 || o.ElapsedMS > 30000 || o.Issues == nil || len(o.Issues) > 32 || (o.Status == "ok") != (len(o.Issues) == 0) {
		return false
	}
	switch o.Status {
	case "ok", "warning", "critical", "unknown":
	default:
		return false
	}
	for _, code := range o.Issues {
		if siteLabel(code) == "未核验" {
			return false
		}
	}
	if o.Snapshot == nil {
		return o.Status == "unknown" && r.Version == "" && r.Schema == 0 && r.Membership == "" && r.Oldest == 0 && r.Newest == 0
	}
	s := o.Snapshot
	if s.Checked < start-120 || s.Checked > end+30 || s.TLSExpiry < start || s.Minimum < 0 ||
		s.PrimaryFree != nil && *s.PrimaryFree < 0 || s.ReplicaFree != nil && *s.ReplicaFree < 0 {
		return false
	}
	if r.Version == "" && r.Schema != 0 || r.Version != "" && (!historyVersion.MatchString(r.Version) || r.Schema < 1 || r.Schema > 65535) {
		return false
	}
	if q := s.Readings; q != nil {
		for _, quota := range []siteQuota{q.Ordinary, q.Agent, q.SSH} {
			if quota.Limit <= 0 || quota.Limit > 1<<40 || quota.Used < 0 || quota.Used > 1<<40 || quota.Remaining != max(0, quota.Limit-quota.Used) {
				return false
			}
		}
		if q.Pending != nil && *q.Pending < 0 || q.Full != nil && *q.Full < 0 || (q.Fresh > 0) != (q.Pending != nil) || (q.Fresh > 0) != (q.Full != nil) {
			return false
		}
	}
	if r.Membership == "" {
		return r.Oldest == 0 && r.Newest == 0
	}
	return s.Readings != nil && s.Readings.Fresh > 0 && s.Readings.Stale+s.Readings.Unknown == 0 &&
		proofDigest(r.Membership) && r.Oldest <= r.Newest && r.Oldest > s.Checked-90 && r.Newest <= s.Checked+1
}

func (l *sitesLedger) targets(configPath string) ([]siteTarget, error) {
	list, err := readSitesProfile(configPath)
	if err != nil {
		return nil, err
	}
	if len(list) != len(l.plan.Sites) {
		return nil, errHistoryBinding
	}
	targets := make(map[string]siteTarget, len(list))
	for _, t := range list {
		targets[t.profile.Alias] = t
	}
	ordered := make([]siteTarget, len(list))
	for i, approved := range l.plan.Sites {
		t, ok := targets[approved.Alias]
		if !ok {
			return nil, errHistoryBinding
		}
		pin := bindHistorySite(l.key, t)
		// Invalid local material produces an unknown observation and no
		// request for this center. Every usable CA must match the plan.
		if pin.Endpoint != approved.Endpoint || t.failure == "" && pin.Trust != approved.Trust {
			return nil, errHistoryBinding
		}
		ordered[i] = t
	}
	return ordered, nil
}

func (o historyOptions) sample(ctx context.Context, clock func() time.Time) (historyEntry, error) {
	l, err := o.open(ctx, clock(), true)
	if err != nil {
		return historyEntry{}, err
	}
	defer l.close()
	targets, err := l.targets(o.config)
	if err != nil {
		return historyEntry{}, err
	}
	start := clock().Unix()
	slot := l.plan.slot(start)
	if slot == 0 || l.last != nil && start < l.last.Finished {
		return historyEntry{}, errHistoryInput
	}
	if slot > l.plan.Slots {
		return historyEntry{}, errHistoryEnded
	}
	if l.last != nil && slot <= l.last.Slot {
		return historyEntry{}, errHistoryDuplicate
	}
	if err := ctx.Err(); err != nil {
		return historyEntry{}, err
	}
	e := historyEntry{Format: historyEntryV1, Slot: slot, Started: start, Previous: l.head(), Sites: make([]historyReading, len(targets))}
	var wg sync.WaitGroup
	for i := range targets {
		wg.Go(func() { e.Sites[i] = targets[i].history(ctx, l.key) })
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return historyEntry{}, err
	}
	e.Finished = clock().Unix()
	for i, r := range e.Sites {
		if s := r.Site.Snapshot; s != nil && s.Checked <= l.latest[i] {
			e.Sites[i] = historyReading{Site: siteObservation{
				Alias: r.Site.Alias, Status: "unknown", Issues: []string{"stale_sample"}, ElapsedMS: r.Site.ElapsedMS,
			}}
		}
	}
	if err := l.publish(ctx, &e); err != nil {
		return historyEntry{}, err
	}
	return e, nil
}
