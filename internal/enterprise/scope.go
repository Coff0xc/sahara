// Package enterprise validates approved metadata. It does not discover hosts,
// provision services, or turn a submitted approval reference into permission.
package enterprise

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"time"
	_ "time/tzdata"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/canonical"
)

const ScopeFormat = "sahara-site-scope-v1"

type Scope struct {
	Format   string `json:"format"`
	Revision int    `json:"revision"`
	Source   string `json:"source"`
	Tenant   string `json:"tenant_id"`
	Sites    []Site `json:"sites"`
}

// The standard decoder also accepts case-insensitive aliases. Do not allow
// them to override any field in a reviewed scope, including nested budgets.
func (s *Scope) UnmarshalJSON(raw []byte) error {
	type plain Scope
	var candidate plain
	var shape map[string]any
	if Decode(bytes.NewReader(raw), &candidate) != nil || json.Unmarshal(raw, &shape) != nil || shape == nil || !metadataKeys(shape, true) {
		return errors.New("invalid scope fields")
	}
	// Other missing numeric inputs fail the positive-value check. Zero burst
	// is valid only when the customer has explicitly declared a zero.
	sites, _ := shape["sites"].([]any)
	for _, entry := range sites {
		site, _ := entry.(map[string]any)
		if budget, ok := site["budget"].(map[string]any); ok && budget["burst_events"] == nil {
			return errors.New("burst_events must be declared")
		}
	}
	*s = Scope(candidate)
	return nil
}

// Both the scope and placement formats use lowercase ASCII field names.
// A scope may carry null lists to obtain specific missing-coverage reports.
func metadataKeys(v any, allowNull bool) bool {
	switch x := v.(type) {
	case nil:
		return allowNull
	case map[string]any:
		for key, value := range x {
			if !validID(key) || !metadataKeys(value, allowNull) {
				return false
			}
		}
	case []any:
		for _, value := range x {
			if !metadataKeys(value, allowNull) {
				return false
			}
		}
	}
	return true
}

type Placement struct {
	Zone     string   `json:"zone_id"`
	Position string   `json:"position_id"`
	Approval string   `json:"approval_ref"`
	Services []string `json:"services"`
}
type Destination struct {
	ID       string   `json:"receiver_id"`
	Region   string   `json:"region_id"`
	Fields   []string `json:"fields"`
	Purpose  string   `json:"purpose"`
	Approval string   `json:"approval_ref"`
}
type Site struct {
	ID             string        `json:"site_id"`
	Region         string        `json:"region_id"`
	Residency      string        `json:"owner_region"`
	Topology       string        `json:"topology"`
	Authority      string        `json:"authority_id"`
	Timezone       string        `json:"timezone"`
	Maintenance    []string      `json:"maintenance"`
	Approval       string        `json:"approval_ref"`
	ValidUntil     time.Time     `json:"expires_at"`
	OfflineSeconds int64         `json:"offline_seconds"`
	RetentionDays  int           `json:"retention_days"`
	Placements     []Placement   `json:"positions"`
	Destinations   []Destination `json:"destinations"`
	Required       []string      `json:"required"`
	Optional       []string      `json:"optional"`
	Claims         []string      `json:"claims"`
	Owner          string        `json:"owner"`
	Reviewer       string        `json:"reviewer"`
	Observer       string        `json:"observer"`
	SampleSource   string        `json:"sample_source"`
	Budget         Budget        `json:"budget"`
}

type Budget struct {
	Rate       int64  `json:"events_per_second"`
	Burst      int64  `json:"burst_events"`
	Offline    int64  `json:"outage_seconds"`
	Capacity   int64  `json:"queue_events"`
	Recovery   int64  `json:"recovery_seconds"`
	Throughput int64  `json:"recovery_events_per_second"`
	EventBytes int64  `json:"measured_event_bytes"`
	Available  int64  `json:"queue_bytes"`
	RTO        int64  `json:"rto_seconds"`
	RPO        *int64 `json:"rpo_seconds"`
}

type ScopeReport struct {
	Site     string   `json:"site_id"`
	MinQueue int64    `json:"min_queue_events,omitempty"`
	MinRate  int64    `json:"min_recovery_eps,omitempty"`
	Blockers []string `json:"blockers"`
}

var identifier = regexp.MustCompile("^[a-z][a-z0-9_-]{0,62}$")

func validID(s string) bool { return identifier.MatchString(s) }
func uniqueIDs(list []string) bool {
	seen := map[string]bool{}
	for _, s := range list {
		if !validID(s) || seen[s] {
			return false
		}
		seen[s] = true
	}
	return true
}

// Decode rejects duplicate fields, extra documents, and unexpected input.
// The CLI never prints parse errors containing the submitted field values.
func Decode(r io.Reader, out any) error {
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || len(raw) > limit || !utf8.Valid(raw) || canonical.ValidateUniqueJSONKeys(raw) != nil {
		return errors.New("invalid enterprise input")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(out) != nil {
		return errors.New("invalid enterprise fields")
	}
	return nil
}

func (s Scope) Check(now time.Time) ([]ScopeReport, error) {
	if s.Format != ScopeFormat || s.Revision < 1 || !validID(s.Tenant) || len(s.Sites) == 0 || !slices.Contains([]string{"synthetic", "proposal"}, s.Source) {
		return nil, errors.New("invalid scope header")
	}
	seen := map[string]bool{}
	var reports []ScopeReport
	for _, site := range s.Sites {
		if !validID(site.ID) || seen[site.ID] {
			return nil, errors.New("invalid or repeated site")
		}
		seen[site.ID] = true
		reports = append(reports, site.check(now))
	}
	return reports, nil
}

func (s Site) check(now time.Time) ScopeReport {
	r := ScopeReport{Site: s.ID, Blockers: []string{}}
	block := func(code string) { r.Blockers = append(r.Blockers, code) }
	if !validID(s.Region) || !validID(s.Residency) || !validID(s.Authority) || !slices.Contains([]string{"appliance", "independent", "regional_cluster"}, s.Topology) {
		block("invalid_topology")
	}
	if !validID(s.Approval) {
		block("authorization_missing")
	}
	if _, err := s.ValidUntil.MarshalJSON(); err != nil || s.OfflineSeconds <= 0 || s.OfflineSeconds > 365*86400 || !s.ValidUntil.After(now) || s.ValidUntil.Sub(now) < time.Duration(s.OfflineSeconds)*time.Second {
		block("authorization_window_invalid")
	}
	if s.RetentionDays < 1 {
		block("retention_unknown")
	}
	if _, err := time.LoadLocation(s.Timezone); err != nil || s.Timezone == "" || s.Timezone == "Local" {
		block("timezone_invalid")
	}
	if len(s.Maintenance) != 2 {
		block("maintenance_invalid")
	} else {
		start, e1 := time.Parse("15:04", s.Maintenance[0])
		end, e2 := time.Parse("15:04", s.Maintenance[1])
		if e1 != nil || e2 != nil || start.Equal(end) {
			block("maintenance_invalid")
		}
	}
	if !uniqueIDs([]string{s.Owner, s.Reviewer, s.Observer}) || !validID(s.SampleSource) {
		block("independent_review_missing")
	}
	if len(s.Required) == 0 || !uniqueIDs(s.Required) || !uniqueIDs(s.Optional) || !uniqueIDs(s.Claims) {
		block("scope_invalid")
	}
	for _, f := range s.Optional {
		if slices.Contains(s.Required, f) {
			block("conflicting_feature")
			break
		}
	}
	positions := map[string]bool{}
	available := map[string]bool{}
	if len(s.Placements) == 0 {
		block("position_missing")
	}
	for i, p := range s.Placements {
		if !validID(p.Zone) || !validID(p.Position) || positions[p.Position] || !validID(p.Approval) || !uniqueIDs(p.Services) || len(p.Services) == 0 {
			block(fmt.Sprintf("position_%d_unapproved", i))
			continue
		}
		positions[p.Position] = true
		for _, f := range p.Services {
			if !slices.Contains(s.Required, f) && !slices.Contains(s.Optional, f) {
				block(fmt.Sprintf("position_%d_outside_scope", i))
			}
			available[f] = true
		}
	}
	for _, f := range s.Required {
		if !available[f] {
			block("required_service_uncovered")
		}
	}
	if s.Destinations == nil {
		block("destinations_undeclared")
	}
	receivers := map[string]bool{}
	for i, d := range s.Destinations {
		if !validID(d.ID) || receivers[d.ID] || !validID(d.Region) || !validID(d.Approval) || !validID(d.Purpose) || len(d.Fields) == 0 || !uniqueIDs(d.Fields) {
			block(fmt.Sprintf("destination_%d_unapproved", i))
		}
		receivers[d.ID] = true
		for _, f := range d.Fields {
			if !slices.Contains([]string{"health", "revision", "queue_age", "event_count", "window"}, f) {
				block(fmt.Sprintf("destination_%d_field_forbidden", i))
				break
			}
		}
	}
	b := s.Budget
	if b.RTO <= 0 || b.RPO == nil || *b.RPO < 0 {
		block("recovery_target_missing")
	}
	if b.Rate <= 0 || b.Burst < 0 || b.Offline <= 0 || b.Recovery <= 0 || b.Capacity <= 0 || b.Throughput <= 0 || b.EventBytes <= 0 || b.Available <= 0 {
		block("capacity_unknown")
	} else if b.Rate > 1e9 || b.Offline > 365*86400 || b.Burst > 1e15 || b.Recovery > 365*86400 {
		block("load_out_of_range")
	} else {
		r.MinQueue = b.Rate*b.Offline + b.Burst
		r.MinRate = b.Rate + (r.MinQueue+b.Recovery-1)/b.Recovery
		if r.MinQueue > b.Capacity {
			block("queue_insufficient")
		}
		if r.MinQueue > b.Available/b.EventBytes {
			block("disk_insufficient")
		}
		if r.MinRate > b.Throughput {
			block("drain_rate_insufficient")
		}
		if b.Offline > s.OfflineSeconds {
			block("offline_authorization_short")
		}
	}
	return r
}
