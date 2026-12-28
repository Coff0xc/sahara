package app

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/pilot"
	"github.com/Coff0xc/sahara/internal/storage"
)

// Private diagnostic subset. Existing site status JSON intentionally omits it.
type pilotQueueStats struct {
	Recovery *struct {
		Since   *float64 `json:"tracked_since"`
		Refused *int64   `json:"capacity_refusals"`
	} `json:"recovery"`
}

type pilotSource struct {
	root                        string
	site                        localSite
	node                        config.Config
	target                      *siteTarget
	profile                     string
	monitorConfig, monitorAlias string
}

// Bind anonymous labels within one study only. Private paths, addresses,
// node ids and credentials never become ledger fields.
func pilotBinding(key ed25519.PrivateKey, site, scope string, fields ...string) string {
	mac := hmac.New(sha256.New, key.Seed())
	raw, _ := json.Marshal(append([]string{"sahara/pilot/v1", site, scope}, fields...))
	mac.Write(raw)
	clear(raw)
	return hex.EncodeToString(mac.Sum(nil))
}

func (c pilotOptions) source(ctx context.Context, s pilot.Spec, key ed25519.PrivateKey) (pilotSource, error) {
	var v pilotSource
	if ctx.Err() != nil {
		return v, errPilotSource
	}
	if s.Topology == "split" {
		if c.site != "" || c.profile == "" || c.alias == "" {
			return v, errPilotSource
		}
		targets, err := readSitesProfile(c.profile)
		if err != nil {
			return v, errPilotSource
		}
		for _, target := range targets {
			if target.profile.Alias != c.alias {
				continue
			}
			if target.failure != "" {
				return v, errPilotSource
			}
			raw, _ := json.Marshal(target.profile)
			v.target = &target
			v.profile = pilotBinding(key, s.Site, "monitor", string(raw), pilot.Digest(target.ca))
			v.monitorConfig, v.monitorAlias = c.profile, c.alias
			return v, nil
		}
		return v, errPilotSource
	}
	if c.profile != "" || c.alias != "" || c.site == "" {
		return v, errPilotSource
	}
	root, err := storage.CanonicalDirectory(c.site)
	if err != nil {
		return v, errPilotSource
	}
	v.root = root
	var inputs []retentionInput
	pin := func(name string, limit int64) bool {
		if !supportLocalPath(name) {
			return false
		}
		ref, err := readRetentionInput(ctx, name, limit)
		if err != nil {
			return false
		}
		inputs = append(inputs, ref)
		return true
	}
	// Pin the contents before reading the manifest and role configuration.
	// Recheck them at the end so a parsed old role cannot inherit a new hash.
	for _, name := range []string{"site.json", "sensor/.env", "terminal/.env", "control/.env"} {
		if !pin(filepath.Join(root, filepath.FromSlash(name)), 1<<20) {
			return v, errPilotSource
		}
	}
	v.site, err = readLocalSite(root)
	if err != nil {
		return v, errPilotSource
	}
	fields := []string{root}
	for _, role := range localRoles {
		cfg, err := v.site.roleConfig(root, role)
		if err != nil {
			return v, errPilotSource
		}
		if role == "sensor" {
			v.node = cfg
		}
		fields = append(fields, role)
	}
	if v.node.ControlCA != "" && !pin(v.node.ControlCA, 1<<20) {
		return v, errPilotSource
	}
	for _, ref := range inputs {
		fields = append(fields, ref.hash)
	}
	// Preserve existing plan bindings for sites without sensor HTTPS. When
	// enabled, bind the exact private material as well as its references
	// in .env: a renewal may reuse all three file names.
	if v.node.SensorTLSCert != "" {
		fields = append(fields, "sensor-https-v1")
		for _, file := range []struct {
			name  string
			limit int64
		}{
			{v.node.SensorTLSCert, sensorTLSChainLimit},
			{v.node.SensorTLSKey, sensorTLSFileLimit},
			{v.node.SensorTLSCA, sensorTLSFileLimit},
		} {
			if filepath.Dir(file.name) != filepath.Join(root, "sensor") || !pin(file.name, file.limit) {
				return pilotSource{}, errPilotSource
			}
			fields = append(fields, inputs[len(inputs)-1].hash)
		}
		if _, err := siteSensorCertificate(v.node, time.Now()); err != nil {
			return pilotSource{}, errPilotSource
		}
	}
	for _, ref := range inputs {
		if !ref.unchanged(ctx) {
			return pilotSource{}, errPilotSource
		}
	}
	v.profile = pilotBinding(key, s.Site, "managed", fields...)
	return v, nil
}

func pilotLocalState(raw string) string {
	switch raw {
	case "ready":
		return "ready"
	case "degraded":
		return "unavailable"
	}
	return "unknown"
}

func pilotLocalQueue(s siteRoleStatus) pilot.Queue {
	q := pilot.Queue{State: pilotLocalState(s.State)}
	if q.State == "unknown" || s.Pending == nil || *s.Pending < 0 || *s.Pending > 200000 || q.State == "ready" && *s.Pending != 0 {
		return pilot.Queue{State: "unknown"}
	}
	n := int64(*s.Pending)
	q.Pending = &n
	if s.queue != nil && s.queue.Recovery != nil {
		r := s.queue.Recovery
		if r.Since != nil && r.Refused != nil && *r.Since > 0 && *r.Since <= float64(time.Now().Unix()+120) && *r.Refused >= 0 && *r.Refused <= 1<<52 {
			q.Recovery = &pilot.Counter{SinceUS: int64(*r.Since * 1e6), Refused: *r.Refused}
		}
	}
	return q
}

func pilotUnknown(code string) pilot.Observation {
	return pilot.Observation{Reason: code, Control: "unknown"}
}

func (v pilotSource) probe(ctx context.Context, p pilot.Plan, key ed25519.PrivateKey) pilot.Observation {
	options := pilotOptions{site: v.root, profile: v.monitorConfig, alias: v.monitorAlias}
	matches := func() bool {
		source, err := options.source(ctx, p.Spec, key)
		return err == nil && source.profile == v.profile
	}
	if !matches() || p.Profile != "" && p.Profile != v.profile {
		return pilotUnknown("configuration")
	}
	if v.target != nil {
		o := v.remote(ctx, p, key)
		if !matches() {
			return pilotUnknown("configuration")
		}
		return o
	}
	release, err := holdSiteAccess(v.root, "")
	if err != nil {
		return pilotUnknown("inactive")
	}
	defer release()
	o := pilot.Observation{Control: pilotLocalState(siteStatusFor(ctx, v.root, v.site, v.node, "control", time.Time{}).State), Reason: "ok"}
	if free, err := storage.Available(filepath.Join(v.root, "control")); err == nil {
		o.Free = &free
	}
	o.Devices = []pilot.Device{{
		Identity: pilotBinding(key, p.Spec.Site, "managed-node", v.site.NodeID)[:32],
		HTTP:     pilotLocalQueue(siteStatusFor(ctx, v.root, v.site, v.node, "sensor", time.Time{})),
		SSH:      pilotLocalQueue(siteStatusFor(ctx, v.root, v.site, v.node, "terminal", time.Time{})),
	}}
	// A change while the role probes were in flight invalidates this reading,
	// regardless of whether the site uses plain HTTP or HTTPS.
	if !matches() {
		return pilotUnknown("configuration")
	}
	return o
}

type pilotRemoteLane struct {
	State    string `json:"state"`
	Reported int64  `json:"reported_at"`
	Usage    *struct {
		Ordinary struct {
			Depth *int64 `json:"depth"`
		} `json:"ordinary"`
		Lifecycle struct {
			Depth *int64 `json:"depth"`
		} `json:"lifecycle"`
		Admission *struct {
			Since   *int64 `json:"tracked_since_us"`
			Refused *int64 `json:"capacity_refusals"`
		} `json:"admission"`
	} `json:"usage"`
}

func (l pilotRemoteLane) reading(at int64) pilot.Queue {
	q := pilot.Queue{State: "unknown"}
	if l.State != "fresh" || l.Reported <= at-90 || l.Reported > at+1 || l.Usage == nil {
		return q
	}
	a, b := l.Usage.Ordinary.Depth, l.Usage.Lifecycle.Depth
	if a == nil || b == nil || *a < 0 || *b < 0 || *a > 100000 || *b > 100000 {
		return q
	}
	n := *a + *b
	q.Pending = &n
	q.State = "ready"
	if n > 0 {
		q.State = "unavailable"
	}
	if c := l.Usage.Admission; c != nil && c.Since != nil && c.Refused != nil && *c.Since > 0 && *c.Since <= (at+120)*1e6 && *c.Refused >= 0 && *c.Refused <= 1<<52 {
		q.Recovery = &pilot.Counter{SinceUS: *c.Since, Refused: *c.Refused}
	}
	return q
}
func (v pilotSource) remote(ctx context.Context, p pilot.Plan, key ed25519.PrivateKey) pilot.Observation {
	var h struct {
		Version  string `json:"pilot_version"`
		Schema   int    `json:"pilot_schema"`
		Readings struct {
			Nodes map[string]struct {
				Registration int                        `json:"registration_version"`
				Remaining    *int64                     `json:"ssh_lifecycle_remaining"`
				Queues       map[string]pilotRemoteLane `json:"queues"`
			} `json:"nodes"`
		} `json:"readings"`
	}
	captured := false
	versionMatch := true
	nodesValid := false
	result := v.target.observeHealth(ctx, func(raw []byte, center *observedCenter, headers http.Header) {
		var body, readings siteObject
		captured = center.Readings != nil && json.Unmarshal(raw, &body) == nil
		if captured {
			body.read("pilot_version", &h.Version)
			body.read("pilot_schema", &h.Schema)
			if body.read("readings", &readings) {
				nodesValid = readings.read("nodes", &h.Readings.Nodes)
			}
		}
		v, s := headers.Values("X-Sahara-Control-Version"), headers.Values("X-Sahara-Control-Schema")
		if len(v)+len(s) != 0 {
			versionMatch = len(v) == 1 && len(s) == 1 && v[0] == h.Version && s[0] == strconv.Itoa(h.Schema)
		}
	})
	snapshot := result.Snapshot
	if !captured || snapshot == nil || snapshot.Readings == nil {
		for _, code := range result.Issues {
			switch code {
			case "authorization_denied":
				return pilotUnknown("unauthorized")
			case "tls_untrusted", "ca_invalid":
				return pilotUnknown("tls")
			case "stale_sample":
				return pilotUnknown("stale")
			case "role_unconfirmed", "invalid_response":
				return pilotUnknown(code)
			}
		}
		return pilotUnknown("unavailable")
	}
	if h.Version == "" || h.Schema == 0 {
		return pilotUnknown("incomplete")
	}
	if !versionMatch || h.Version != p.Version || h.Schema != p.Schema {
		return pilotUnknown("version")
	}
	if !nodesValid {
		return pilotUnknown("invalid_response")
	}
	r := snapshot.Readings
	o := pilot.Observation{Control: "ready", Free: snapshot.PrimaryFree, Reason: "ok", Limited: r.Offline > 0 || r.Paused > 0 || r.Ordinary.Remaining == 0 || r.SSH.Remaining == 0 || r.Full != nil && *r.Full > 0}
	if !snapshot.Ready {
		o.Control = "unavailable"
	}
	var pending, fresh int64
	for id, n := range h.Readings.Nodes {
		if len(n.Queues) == 0 {
			continue
		} // revoked
		httpLane, httpOK := n.Queues["http"]
		sshLane, sshOK := n.Queues["ssh"]
		if n.Registration <= 0 || !config.ValidNodeID(id) || len(n.Queues) != 2 || !httpOK || !sshOK {
			return pilotUnknown("membership")
		}
		if n.Remaining == nil || *n.Remaining < 0 || *n.Remaining > r.SSH.Remaining {
			return pilotUnknown("invalid_response")
		}
		if *n.Remaining == 0 {
			o.Limited = true
		}
		device := pilot.Device{
			Identity: pilotBinding(key, p.Spec.Site, "remote-node", id, strconv.Itoa(n.Registration))[:32],
			HTTP:     httpLane.reading(snapshot.Checked), SSH: sshLane.reading(snapshot.Checked),
		}
		for _, q := range []pilot.Queue{device.HTTP, device.SSH} {
			if q.Pending != nil {
				fresh++
				pending += *q.Pending
			}
		}
		o.Devices = append(o.Devices, device)
	}
	if len(o.Devices) != p.Spec.Nodes || int64(2*len(o.Devices)) != r.Fresh+r.Stale+r.Unknown {
		return pilotUnknown("membership")
	}
	if fresh != r.Fresh || r.Pending != nil && pending != *r.Pending {
		return pilotUnknown("invalid_response")
	}
	slices.SortFunc(o.Devices, func(a, b pilot.Device) int { return strings.Compare(a.Identity, b.Identity) })
	return o
}
