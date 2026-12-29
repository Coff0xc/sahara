package pilot

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

type Gap struct {
	From  int64 `json:"start_utc"`
	Until int64 `json:"end_utc_exclusive"`
}

type Tenant struct {
	Site      string `json:"site"`
	Storage   string `json:"storage_sha256"`
	Authority string `json:"authority_sha256"`
}

type Objectives struct {
	MinWritesPerSecond int64    `json:"min_writes_per_second"`
	MaxRecoveryMS      int64    `json:"max_recovery_ms"`
	MaxConflicts       int64    `json:"max_write_conflicts"`
	MaxMinutes         int64    `json:"max_maintenance_minutes"`
	MinDrills          int      `json:"min_recovery_drills"`
	Tenants            []Tenant `json:"tenants"`
}

func (o Objectives) valid(site string) bool {
	if o.MinWritesPerSecond < 1 || o.MaxRecoveryMS < 1 || o.MaxConflicts < 0 || o.MaxMinutes < 0 || o.MinDrills < 1 || o.MinDrills > Days ||
		len(o.Tenants) < 2 || len(o.Tenants) > 8 {
		return false
	}
	sites, stores, authorities := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, t := range o.Tenants {
		if !hexID(t.Site, 32) || !hexID(t.Storage, 64) || !hexID(t.Authority, 64) ||
			sites[t.Site] || stores[t.Storage] || authorities[t.Authority] {
			return false
		}
		sites[t.Site], stores[t.Storage], authorities[t.Authority] = true, true, true
	}
	return sites[site]
}

// From and To refer to the ordered tenant list in the signed plan. Every
// directional pair requires at least one recorded authorization decision.
type BoundaryCheck struct {
	From      int    `json:"from"`
	To        int    `json:"to"`
	Decisions int64  `json:"decisions"`
	Crossed   *int64 `json:"unauthorized_allows"`
}

type Drill struct {
	RecoveryMS   int64  `json:"recovery_ms"`
	Acknowledged int64  `json:"acknowledged"`
	Recovered    *int64 `json:"recovered_acknowledged"`
	Rollback     string `json:"rollback"`
}

// Measurements are independently witnessed daily aggregates. No tenant
// identifier, account or individual event is copied out of a source system.
type Measurements struct {
	Plan      string          `json:"plan_sha256"`
	Day       int             `json:"day"`
	Evidence  string          `json:"evidence_sha256"`
	Writes    int64           `json:"mixed_writes"`
	Seconds   int64           `json:"load_seconds"`
	Conflicts *int64          `json:"write_conflicts"`
	Minutes   *int64          `json:"maintenance_minutes"`
	Alerts    *int64          `json:"alerts_reviewed"`
	Effective *int64          `json:"effective_alerts"`
	Handoff   string          `json:"handoff"`
	Recovery  *Drill          `json:"drill,omitempty"`
	Checks    []BoundaryCheck `json:"boundaries"`
}

func (m Measurements) valid(p Plan, pin string, day int) bool {
	o := p.Spec.Objectives
	if o == nil || day < 1 || day > Days || m.Day != day || m.Plan != pin || !hexID(m.Evidence, 64) ||
		m.Writes <= 0 || m.Writes > 1<<45 || m.Seconds <= 0 || m.Seconds > DaySeconds ||
		m.Conflicts == nil || *m.Conflicts < 0 || *m.Conflicts > m.Writes || m.Minutes == nil || *m.Minutes < 0 || *m.Minutes > 1<<30 ||
		m.Alerts == nil || *m.Alerts < 0 || *m.Alerts > 1<<32 || m.Effective == nil || *m.Effective < 0 || *m.Effective > *m.Alerts ||
		!slices.Contains([]string{"confirmed", "failed", "unknown"}, m.Handoff) {
		return false
	}
	if d := m.Recovery; d != nil && (d.RecoveryMS <= 0 || d.Acknowledged < 1 || d.Acknowledged > 1<<45 || d.Recovered == nil || *d.Recovered < 0 ||
		*d.Recovered > d.Acknowledged || !slices.Contains([]string{"pass", "fail", "unknown"}, d.Rollback)) {
		return false
	}
	pairs := map[[2]int]bool{}
	for _, b := range m.Checks {
		pair := [2]int{b.From, b.To}
		if pairs[pair] || b.From == b.To || min(b.From, b.To) < 0 || max(b.From, b.To) >= len(o.Tenants) || b.Decisions < 1 || b.Decisions > 1<<36 ||
			b.Crossed == nil || *b.Crossed < 0 || *b.Crossed > b.Decisions {
			return false
		}
		pairs[pair] = true
	}
	return true
}

type Assessment struct {
	Objectives         Objectives     `json:"objectives"`
	Version            string         `json:"version"`
	Schema             int            `json:"schema"`
	Days               []Measurements `json:"witnessed_days"`
	LoadDays           int            `json:"load_days"`
	RecoveryDrills     int            `json:"drills_at_load"`
	SlowDrills         int            `json:"slow_drills"`
	WorstMS            int64          `json:"worst_recovery_ms,omitempty"`
	Lost               int64          `json:"loss_of_acknowledged_records"`
	Conflicts          int64          `json:"write_conflicts"`
	Pairs              int            `json:"tested_directions"`
	Crossed            int64          `json:"unauthorized_allows"`
	Effective          int64          `json:"effective_alerts"`
	Reviewed           int64          `json:"alerts_reviewed"`
	Minutes            int64          `json:"maintenance_minutes"`
	Rollbacks          int            `json:"passed_rollbacks_at_load"`
	Handoffs           int            `json:"confirmed_handoffs"`
	ReviewAlternatives bool           `json:"compare_isolated_sites_or_storage"`
	ReleaseApproved    bool           `json:"release_approved"`
}

func (r *Report) assess() {
	a := r.Assessment
	o := a.Objectives
	pairs := map[[2]int]bool{}
	evidence := map[string]bool{}
	fail := func(code string) {
		r.issue(code)
		if r.Scope == "field" {
			r.Status = "failed"
		}
	}
	for _, m := range a.Days {
		if evidence[m.Evidence] {
			fail("reused_daily_evidence")
			continue
		}
		evidence[m.Evidence] = true
		atLoad := m.Writes/m.Seconds >= o.MinWritesPerSecond
		if atLoad {
			a.LoadDays++
		}
		a.Conflicts += *m.Conflicts
		a.Minutes += *m.Minutes
		a.Reviewed += *m.Alerts
		a.Effective += *m.Effective
		if m.Handoff == "confirmed" {
			a.Handoffs++
		}
		if m.Handoff == "failed" {
			fail("handoff_failed")
		}
		if d := m.Recovery; d != nil {
			if atLoad {
				a.RecoveryDrills++
				if d.Rollback == "pass" {
					a.Rollbacks++
				}
				if d.RecoveryMS > o.MaxRecoveryMS {
					a.SlowDrills++
				}
			}
			a.WorstMS = max(a.WorstMS, d.RecoveryMS)
			a.Lost += d.Acknowledged - *d.Recovered
			if d.Rollback == "fail" {
				fail("rollback_failed")
			}
		}
		for _, b := range m.Checks {
			if atLoad {
				pairs[[2]int{b.From, b.To}] = true
			}
			a.Crossed += *b.Crossed
		}
	}
	a.Pairs = len(pairs)
	if len(a.Days) < Days {
		r.issue("daily_metrics_missing")
	}
	if a.LoadDays < Days {
		r.issue("load_not_demonstrated")
	}
	if a.Handoffs < Days {
		r.issue("handoff_unconfirmed")
	}
	if a.RecoveryDrills < o.MinDrills || a.Rollbacks < o.MinDrills {
		r.issue("recovery_unconfirmed")
	}
	if a.Pairs != len(o.Tenants)*(len(o.Tenants)-1) {
		r.issue("tenant_coverage_incomplete")
	}
	if a.Crossed > 0 {
		fail("tenant_boundary_violation")
	}
	if a.Lost > 0 {
		fail("acknowledged_records_lost")
	}
	if a.WorstMS > o.MaxRecoveryMS {
		fail("recovery_budget")
	}
	if a.Conflicts > o.MaxConflicts {
		fail("write_conflict_budget")
	}
	if a.Minutes > o.MaxMinutes {
		fail("maintenance_budget")
	}
	if len(r.Issues) > 0 && r.Status == "observations_within_budget" {
		r.Status = "incomplete"
	}
	a.ReviewAlternatives = a.SlowDrills >= 2 || (a.LoadDays == Days && a.Conflicts > o.MaxConflicts)
}

func (r Report) Readable() string {
	var b strings.Builder
	utc := func(t int64) string { return time.Unix(t, 0).UTC().Format(time.RFC3339) }
	fmt.Fprintf(&b, "Sahara · 试点核验 / Pilot verification\n%s · %s · %s\n%s — %s\n", r.Scope, r.Topology, r.Status, utc(r.From), utc(r.Until))
	fmt.Fprintf(&b, "计划 / Plan  %s\n候选 / Candidate  %s\n部署 / Deployment  %s\n", r.Plan, r.Candidate, r.Configuration)
	witnessed := 0
	for _, day := range r.Days {
		if day.Witnessed {
			witnessed++
		}
	}
	fmt.Fprintf(&b, "采样 / Samples  %d / %d · 独立签收 / Witnessed days  %d / %d\n缺采 / Missing  %d · 队列拒收下界 / Refusals ≥ %d\n", r.Captured, r.Due, witnessed, Days, r.Missing, r.Refused)
	for _, g := range r.Gaps {
		fmt.Fprintf(&b, "缺采时段 / Missing interval  %s — %s\n", utc(g.From), utc(g.Until))
	}
	if a := r.Assessment; a != nil {
		fmt.Fprintf(&b, "版本 / Version  %s · Schema %d · 负载达标日 / Days at load  %d / %d\n", a.Version, a.Schema, a.LoadDays, Days)
		if len(a.Days) == 0 {
			b.WriteString("未提交日报，告警、工时、恢复和隔离结果未知。 / No daily metrics. Alerts, labor, recovery and isolation are unknown.\n")
		} else {
			fmt.Fprintf(&b, "已签收指标 / Days with measurements  %d / %d\n", len(a.Days), Days)
			fmt.Fprintf(&b, "有效告警 / Effective alerts  %d / %d · 维护工时 / Maintenance hours  %.2f · 交接 / Handoffs  %d\n", a.Effective, a.Reviewed, float64(a.Minutes)/60, a.Handoffs)
			fmt.Fprintf(&b, "恢复演练 / Drills at load  %d · 回退成功 / Rollbacks  %d · 写入冲突 / Conflicts  %d\n", a.RecoveryDrills, a.Rollbacks, a.Conflicts)
			if a.WorstMS > 0 {
				fmt.Fprintf(&b, "最长恢复 / Worst recovery  %d ms · 已确认记录丢失 / Acknowledged loss  %d\n", a.WorstMS, a.Lost)
			}
			fmt.Fprintf(&b, "隔离检查方向 / Tenant directions  %d / %d · 越权放行 / Unauthorized allows  %d\n", a.Pairs, len(a.Objectives.Tenants)*(len(a.Objectives.Tenants)-1), a.Crossed)
			if a.ReviewAlternatives {
				b.WriteString("建议比较分站或存储方案 / Compare isolated sites or storage options\n")
			}
		}
	}
	for _, issue := range r.Issues {
		fmt.Fprintf(&b, "待核验 / Finding  %s\n", issue)
	}
	b.WriteString("试点结果不授权发布。 / This report does not authorize a release.\n")
	return b.String()
}
