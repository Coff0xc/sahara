package app

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/Coff0xc/sahara/internal/config"
)

const (
	quotaNodes     = "TRAP_MAX_NODES"
	quotaEvents    = "TRAP_MAX_EVENTS"
	quotaLifecycle = "TRAP_SSH_LIFECYCLE_MAX_EVENTS"
	quotaLifeNode  = "TRAP_SSH_LIFECYCLE_MAX_EVENTS_PER_NODE"
	quotaSpool     = "TRAP_SPOOL_LIMIT"
)

// Use the same contiguous ranges as Config.Validate. Do not infer the
// supported maximum from the default or an observed benchmark.
func capacityCeiling(start int, set func(*config.Config, int)) uint64 {
	low, high := start, 1<<31-1
	for low < high {
		n := low + (high-low+1)/2
		cfg := config.Defaults()
		set(&cfg, n)
		if cfg.Validate() == nil {
			low = n
		} else {
			high = n - 1
		}
	}
	return uint64(low)
}

func (r *capacityReport) limits(o capacityOptions, ordinary, agent, life uint64, c *capacityMath) {
	cfg := o.cfg
	nodeMax := capacityCeiling(cfg.MaxNodes, func(v *config.Config, n int) { v.MaxNodes = n })
	eventMax := capacityCeiling(cfg.MaxEvents, func(v *config.Config, n int) { v.MaxEvents = n })
	sshMax := capacityCeiling(cfg.SSHLifecycleMaxEvents, func(v *config.Config, n int) { v.SSHLifecycleMaxEvents = n; v.SSHLifecycleMaxEventsPerNode = n })
	spoolMax := capacityCeiling(cfg.SpoolLimit, func(v *config.Config, n int) { v.SpoolLimit = n })
	if o.Layout == "fleet" {
		spoolMax = uint64(cfg.SpoolLimit)
	}
	check := func(scope, name string, required uint64, configured int, maximum uint64) {
		if required == 0 {
			return
		}
		q := capacityQuota{Scope: scope, Setting: name, Required: required, Configured: uint64(configured), Maximum: maximum, State: "within_model"}
		if o.Layout == "fleet" && name == quotaSpool {
			q.Setting = "fleet_fixed_per_lane"
		}
		if required > maximum {
			q.State = "blocked"
			advice := "目标超过配置允许的上限。减少单中心负载，或在满足留存要求的前提下缩短在线窗口后重算"
			if name == quotaNodes {
				advice = "单中心注册数超过上限。重新分配节点到独立中心并分别核算，每个中心有独立的配置和授权范围"
			}
			if name == quotaSpool {
				advice = "单通道积压超过上限。缩短断线目标或减少最忙通道负载，其他通道的空位不可挪用"
				if o.Layout == "fleet" {
					advice += "。fleet 固定使用内置限额，不读取设备 .env"
				}
			}
			r.issue("blocked", "above_supported_max", scope, advice)
		} else if required > q.Configured || name != quotaNodes && required*5 >= q.Configured*4 {
			q.State = "adjust"
			// Keep the proposed occupancy strictly below storage check's default
			// 80 percent warning, constrained by actual configuration support.
			target := required
			if name != quotaNodes {
				target = required*5/4 + 1
			}
			code := "quota_warning"
			if required > q.Configured {
				code = "quota_shortfall"
			}
			advice := "在使用该配额的角色评估提高 " + name + "，按候选值复测"
			if target > maximum {
				advice = "即使达到支持上限仍会触及 80% 预警。重新核对峰值和余量"
				if q.Setting == "fleet_fixed_per_lane" {
					advice = "fleet 队列固定，须在该设备实测断线积压峰值并调整负载目标"
				}
			}
			r.issue("adjust", code, scope, advice)
			if next := min(target, maximum); next > q.Configured {
				r.Changes[name] = max(r.Changes[name], next)
			}
		}
		r.Quotas = append(r.Quotas, q)
	}
	check("registered_nodes", quotaNodes, o.Nodes, cfg.MaxNodes, nodeMax)
	check("ordinary", quotaEvents, ordinary, cfg.MaxEvents, eventMax)
	check("agent_events", quotaEvents, agent, cfg.MaxEvents, eventMax)
	check("ssh_lifecycle", quotaLifecycle, c.mul(life, o.Nodes), cfg.SSHLifecycleMaxEvents, sshMax)
	check("ssh_per_node", quotaLifeNode, life, cfg.SSHLifecycleMaxEventsPerNode, sshMax)
	for _, v := range r.Lanes {
		check(v.Lane+"_queue", quotaSpool, v.Backlog, cfg.SpoolLimit, spoolMax)
	}
	if need := r.Changes[quotaLifeNode]; need > uint64(cfg.SSHLifecycleMaxEvents) {
		r.Changes[quotaLifecycle] = max(r.Changes[quotaLifecycle], need)
	}
	// One setting can constrain several independent pools. Do not publish
	// a smaller pool's candidate if it cannot cover the largest pool.
	for _, q := range r.Quotas {
		if q.State == "blocked" {
			delete(r.Changes, q.Setting)
			if q.Setting == quotaLifecycle {
				delete(r.Changes, quotaLifeNode)
			}
		}
	}
	if r.Changes[quotaEvents] > 0 {
		r.Notes = append(r.Notes, "普通事件和 Agent 独立计数，TRAP_MAX_EVENTS 同时设定两个池，建议取需要值中较大者。")
	}
}

func capacityText(p *uint64) string {
	if p == nil {
		return "未知"
	}
	return strconv.FormatUint(*p, 10)
}

func (r capacityReport) write(w io.Writer) error {
	var b strings.Builder
	o := r.Options
	state := map[string]string{"within_model": "给定条件下未触线", "adjust": "需要调整", "blocked": "目标超限", "unknown": "输入不完整"}
	fmt.Fprintf(&b, "安装前容量规划 · %s\n", state[r.Decision])
	fmt.Fprintf(&b, "%s，%d 台节点，断线 %d 秒，留存 %d 天，清理滞后 %d 秒，副本 %d 份，检查点保留 %d 份\n", o.Layout, o.Nodes, o.Offline, o.Days, o.Lag, o.Replicas, o.Keep)
	fmt.Fprintf(&b, "控制固定增量 %d MiB，每节点固定增量 %d MiB，检查点峰值 %d 份等量\n", o.ControllerBase, o.NodeBase, r.BackupCopies)
	fmt.Fprintf(&b, "巡检保留线 %d MiB，中心和节点配置的磁盘保留线分别为 %d / %d MiB\n", o.MinFree, o.ServiceFloor, o.NodeFloor)
	for _, v := range r.Lanes {
		fmt.Fprintf(&b, "- %s 每节点 %d 条/小时，额外突发 %d 条，中心/队列单条字节 %s/%s，稳态 %d 条，积压 %d 条，中心合计 %d 条\n", v.Lane, v.PerHour, v.Burst, capacityText(v.Center), capacityText(v.Queue), v.Base, v.Backlog, v.PeakAll)
	}
	if r.Drain != nil {
		fmt.Fprintf(&b, "排空目标要求全部节点在 %d 秒内共确认至少 %d 条，需实测验证。\n", o.Drain, *r.Drain)
	}
	fmt.Fprintln(&b, "\n条数配额    目标 / 设定值 / 支持上限")
	for _, q := range r.Quotas {
		fmt.Fprintf(&b, "- %s    %d / %d / %d    %s    %s\n", q.Scope, q.Required, q.Configured, q.Maximum, q.Setting, state[q.State])
	}
	fmt.Fprintln(&b, "\n磁盘预算")
	for _, d := range r.Volumes {
		fmt.Fprintf(&b, "- %s    估算 %s 字节，已知部分含 %d MiB 保留线至少 %d MiB，预算 %s MiB    %s\n", d.Area, capacityText(d.Peak), d.Reserve, d.Minimum, capacityText(d.Available), state[d.State])
	}
	for _, issue := range r.Findings {
		fmt.Fprintf(&b, "- %s    %s\n", issue.Area, issue.Action)
	}
	if len(r.Changes) > 0 {
		fmt.Fprintln(&b, "\n待验证的单项配额建议（未写入）")
		for _, key := range slices.Sorted(maps.Keys(r.Changes)) {
			fmt.Fprintf(&b, "- %s=%d\n", key, r.Changes[key])
		}
	}
	fmt.Fprintln(&b, "\n算法和未验证项")
	for _, line := range r.Formula {
		fmt.Fprintln(&b, "-", line)
	}
	for _, line := range r.Notes {
		fmt.Fprintln(&b, "-", line)
	}
	_, err := io.WriteString(w, b.String())
	return err
}
