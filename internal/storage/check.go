package storage

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/backup"
)

// Thresholds affect the monitoring exit status only. The service retains
// its own limits for accepting events and enforcing delivery guarantees.
type Thresholds struct {
	WarnPercent, CriticalPercent, WarnDays int
	MinFreeMiB                             int64
	QueueAge, BackupAge                    time.Duration
}

func (p Thresholds) Validate() error {
	if p.WarnPercent < 1 || p.CriticalPercent <= p.WarnPercent || p.CriticalPercent > 100 ||
		p.MinFreeMiB < 0 || p.MinFreeMiB > 1<<40 || p.WarnDays < 1 || p.WarnDays > 365 ||
		p.QueueAge < time.Second || p.QueueAge > 365*24*time.Hour || p.BackupAge < 0 || p.BackupAge > 365*24*time.Hour ||
		p.BackupAge > 0 && p.BackupAge < time.Second {
		return errors.New("storage check requires 1 <= warn-percent < critical-percent <= 100, nonnegative min-free-mib, warn-days 1..365, ages from 1s to 365d (0 disables backup-age)")
	}
	return nil
}

type Finding struct {
	Level  string `json:"level"`
	Code   string `json:"code"`
	Area   string `json:"area"`
	Action string `json:"action"`
}

type Assessment struct {
	Format   string                  `json:"format"`
	State    string                  `json:"state"`
	Findings []Finding               `json:"findings"`
	Backup   *backup.RehearsalStatus `json:"control_backup,omitempty"`
	Sample   Report                  `json:"sample"`
}

var ranks = map[string]int{"ok": 0, "warning": 1, "unknown": 2, "critical": 3}

func (a *Assessment) add(level, code, area, action string) {
	if ranks[level] > ranks[a.State] {
		a.State = level
	}
	a.Findings = append(a.Findings, Finding{level, code, area, action})
}

func Assess(r Report, opts Options, p Thresholds) Assessment {
	a := Assessment{Format: "sahara-storage-check-v1", State: "ok", Findings: []Finding{}, Sample: r}
	role := "state"
	if opts.Site {
		role = "control"
	}
	cfg, known := opts.Settings[role]
	for _, w := range r.Warnings {
		a.add("unknown", w, "sample", "核对采样范围、配置和副本位置，排除读取失败后重新检查")
	}
	for _, name := range slices.Sorted(maps.Keys(r.Free)) {
		free := r.Free[name]
		if free == nil {
			continue
		}
		floor := p.MinFreeMiB << 20
		if name == "state" && known {
			floor = max(floor, int64(cfg.MinimumDiskMB)<<20)
		}
		if *free <= floor {
			a.add("critical", "free_space_low", name, "检查所在卷的可用空间和保留线，扩容后再执行归档或迁移")
		} else if r.Trend != nil {
			v := r.Trend.Volumes[name]
			estimate := project(v.Consumed, *free, floor, r.Trend.Window)
			if estimate.Days != nil && *estimate.Days <= float64(p.WarnDays) {
				a.add("warning", "disk_exhaustion_projected", name, "按近期卷净消耗预计将触线，复测峰值并安排扩容")
			}
		}
	}
	hasControl := false
	for _, d := range r.Domains {
		key := d.Role + "/" + d.Kind
		if d.Kind == "control" {
			hasControl = true
		}
		if d.Status == "size_only" {
			continue
		}
		if d.Statistics == nil || d.Status != "ok" {
			a.add("unknown", d.Status, key, "核对数据库版本和日志状态，必要时停机复测，保留所有附属日志")
			continue
		}
		a.checkDomain(d, key, p)
	}
	if p.BackupAge > 0 {
		if hasControl && known && cfg.StateDir != "" {
			status := backup.LastRehearsal(cfg.StateDir, cfg.AuditKey, r.CheckedAt)
			a.Backup = &status
		}
		if a.Backup == nil || a.Backup.State != "recorded" {
			a.add("unknown", "backup_unverified", "control", "核对中心目录及密钥，完成 checkpoint --record-status 试恢复")
		} else if r.CheckedAt.Sub(time.Unix(a.Backup.VerifiedAt, 0)) > p.BackupAge {
			a.add("warning", "backup_stale", "control", "最近中心备份试恢复已超时，检查 checkpoint 任务和备份介质")
		}
	}
	if !r.Complete && a.State == "ok" {
		a.add("unknown", "sample_incomplete", "sample", "采样不完整，请核查运行库")
	}
	return a
}

func (a *Assessment) checkDomain(d *Domain, key string, p Thresholds) {
	stats := d.Statistics
	counters := stats.Counters
	trend := a.Sample.Trend
	queue := d.Kind == "http_outbox" || d.Kind == "ssh_outbox" || d.Kind == "agent_outbox"
	for _, name := range slices.Sorted(maps.Keys(stats.Buckets)) {
		b := stats.Buckets[name]
		area := key + "/" + name
		if b.Capacity != nil {
			used := b.Count
			if d.Kind == "publicai_budget" && b.Expired != nil {
				used -= *b.Expired
			}
			percent := 100 * float64(used) / float64(*b.Capacity)
			if percent >= float64(p.WarnPercent) {
				level := "warning"
				if percent >= float64(p.CriticalPercent) {
					level = "critical"
				}
				action := "复核配额、保留策略及备份，达到上限前安排扩容"
				switch {
				case queue:
					action = "恢复上游接纳和确认。未确认记录禁止按年龄清理"
				case d.Kind == "ai_journal":
					action = "先核验 AI 日志备份，再离线迁移至更大容量"
				case d.Kind == "publicai_budget":
					action = "核查实际活跃来源，等待请求窗口或 UTC 日预算恢复"
				}
				a.add(level, "quota_pressure", area, action)
			}
		}
		if trend != nil {
			if days, ok := trend.DaysToCapacity[area]; ok && days <= float64(p.WarnDays) {
				a.add("warning", "quota_exhaustion_projected", area, "净增长预测将达到上限，复测高峰和清理周期并预留空间")
			}
		}
		if b.Count > 0 && b.OldestAge != nil && *b.OldestAge >= int64(p.QueueAge/time.Second) && (queue || name == "protected_notifications") {
			a.add("warning", "old_backlog", area, "核对上游、重试和投递回执，先恢复处理再考虑已验证的归档")
		}
		if name == "dead_letter" && b.Count > 0 {
			a.add("warning", "dead_letters", area, "复核隔离记录与失败原因，禁止直接重放或丢弃")
		}
		if b.Expired == nil || *b.Expired == 0 {
			continue
		}
		switch d.Kind {
		case "control":
			if counters["retention_archive_required"] != 0 {
				a.add("warning", "archive_due", area, "归档先行已启用，安排停机执行 storage retain 预演并核对结果")
			}
		case "trials":
			a.add("warning", "trial_expired", area, "核对未结实验和签名报告，保留原始记录")
		case "agent_state":
			a.add("warning", "expired_context", area, "核查 Agent 执行上下文及按需过期处理")
		}
	}
	if d.Kind == "control" && counters["retention_archive_required"] != 0 && (counters["expired_budget_rows"] > 0 || counters["expired_notification_events"] > 0) {
		a.add("warning", "archive_due", key, "核对预算及无关联的终态通知，安排归档先行维护")
	}
	for _, name := range []string{"nodes_at_ssh_limit", "trials_at_limit", "accounts_at_change_limit", "cases_at_assignment_limit", "dead_letters"} {
		if counters[name] > 0 {
			a.add("warning", name, key, "核查受限对象的配额或通知死信，保留审计轨迹")
		}
	}
	if queue && trend != nil {
		if delta, exists := trend.QueueRefusals[key]; exists && delta > 0 {
			a.add("critical", "new_refusals", key, "对比采样期间出现新增容量拒收，核查中心接纳与队列扩容")
		} else if !exists && d.Kind != "agent_outbox" && counters["capacity_refusals"] > 0 {
			a.add("unknown", "refusal_history_changed", key, "拒收计数无法与基线对齐，请重新留存同一队列的样本")
		}
	}
}

// Prometheus emits only fixed, bounded labels. Paths, identifiers, descriptive
// actions and arbitrary error strings must never become label values.
func (a Assessment) Prometheus(w io.Writer) error {
	var out bytes.Buffer
	fmt.Fprintf(&out, "# TYPE sahara_storage_check_timestamp_seconds gauge\nsahara_storage_check_timestamp_seconds %d\n", a.Sample.CheckedAt.Unix())
	fmt.Fprintf(&out, "# TYPE sahara_storage_check_status gauge\nsahara_storage_check_status %d\n", ranks[a.State])
	out.WriteString("# TYPE sahara_storage_check_issue gauge\n")
	for _, f := range a.Findings {
		fmt.Fprintf(&out, "sahara_storage_check_issue{level=%q,code=%q,area=%q} 1\n", f.Level, f.Code, f.Area)
	}
	out.WriteString("# TYPE sahara_storage_check_available_bytes gauge\n")
	for _, label := range slices.Sorted(maps.Keys(a.Sample.Free)) {
		if free := a.Sample.Free[label]; free != nil {
			fmt.Fprintf(&out, "sahara_storage_check_available_bytes{volume=%q} %d\n", label, *free)
		}
	}
	out.WriteString("# TYPE sahara_storage_check_allocated_bytes gauge\n")
	for _, d := range a.Sample.Domains {
		fmt.Fprintf(&out, "sahara_storage_check_allocated_bytes{area=%q} %d\n", d.Role+"/"+d.Kind, d.Allocated)
	}
	out.WriteString("# TYPE sahara_storage_check_remaining gauge\n")
	for _, d := range a.Sample.Domains {
		if d.Statistics == nil {
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(d.Statistics.Buckets)) {
			b := d.Statistics.Buckets[name]
			if b.Remaining != nil {
				fmt.Fprintf(&out, "sahara_storage_check_remaining{area=%q} %d\n", d.Role+"/"+d.Kind+"/"+name, *b.Remaining)
			}
		}
	}
	_, err := out.WriteTo(w)
	return err
}
