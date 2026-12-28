package app

import (
	"fmt"
	"math/bits"
	"slices"
)

type capacityLane struct {
	capacityLoad
	Outbox  string  `json:"outbox"`
	Base    uint64  `json:"steady_retained_per_node"`
	Lag     uint64  `json:"during_cleanup_lag_per_node"`
	Backlog uint64  `json:"outage_peak_per_node"`
	Peak    uint64  `json:"overlap_per_node"`
	PeakAll uint64  `json:"overlap_all_nodes"`
	Drain   *uint64 `json:"required_acks_per_node_in_drain_window,omitempty"`
}
type capacityQuota struct {
	Scope      string `json:"scope"`
	Setting    string `json:"setting"`
	Required   uint64 `json:"overlap_rows"`
	Configured uint64 `json:"configured"`
	Maximum    uint64 `json:"supported_max"`
	State      string `json:"state"`
}
type capacityVolume struct {
	Area      string  `json:"volume"`
	Available *uint64 `json:"budget_mib"`
	Partial   uint64  `json:"known_component_bytes"`
	Peak      *uint64 `json:"modeled_bytes"`
	Reserve   uint64  `json:"reserve_mib"`
	Minimum   uint64  `json:"minimum_from_known_mib"`
	State     string  `json:"state"`
}
type capacityIssue struct {
	Level  string `json:"level"`
	Code   string `json:"code"`
	Area   string `json:"scope"`
	Action string `json:"action"`
}
type capacityReport struct {
	Format             string            `json:"format"`
	Decision           string            `json:"decision"`
	ProductionVerified bool              `json:"production_verified"`
	Options            capacityOptions   `json:"assumptions"`
	Lanes              []capacityLane    `json:"channels"`
	Quotas             []capacityQuota   `json:"row_limits"`
	Volumes            []capacityVolume  `json:"volumes"`
	Control            *uint64           `json:"control_equivalent_bytes"`
	Queue              *uint64           `json:"outbox_equivalent_bytes_per_node"`
	Drain              *uint64           `json:"required_acks_all_nodes_in_drain_window,omitempty"`
	BackupCopies       uint64            `json:"checkpoint_peak_equivalents"`
	CheckpointLimit    int64             `json:"single_checkpoint_limit_bytes"`
	Changes            map[string]uint64 `json:"candidate_quota_changes"`
	Findings           []capacityIssue   `json:"findings"`
	Notes              []string          `json:"unverified_assumptions"`
	Formula            []string          `json:"calculation"`
}

func (r *capacityReport) issue(level, code, area, action string) {
	r.Findings = append(r.Findings, capacityIssue{level, code, area, action})
	order := []string{"within_model", "adjust", "unknown", "blocked"}
	if slices.Index(order, level) > slices.Index(order, r.Decision) {
		r.Decision = level
	}
}

// Bound both input and JSON output to exactly representable integers. A
// failed expression invalidates the entire report, including partial totals.
const capacityExact uint64 = 1<<53 - 1
const capacityMiB uint64 = 1 << 20

type capacityMath struct{ failed bool }

func (c *capacityMath) add(values ...uint64) uint64 {
	var total uint64
	for _, n := range values {
		if n > capacityExact-total {
			c.failed = true
			return 0
		}
		total += n
	}
	return total
}
func (c *capacityMath) mul(a, b uint64) uint64 {
	if a != 0 && b > capacityExact/a {
		c.failed = true
		return 0
	}
	return a * b
}
func (c *capacityMath) during(hour, seconds uint64) uint64 {
	hi, lo := bits.Mul64(hour, seconds)
	if hi >= 3600 {
		c.failed = true
		return 0
	}
	n, remainder := bits.Div64(hi, lo, 3600)
	if n > capacityExact {
		c.failed = true
		return 0
	}
	if remainder != 0 {
		return c.add(n, 1)
	}
	return n
}

type capacityBytes struct {
	total   uint64
	missing bool
}

func (a capacityBytes) complete() *uint64 {
	if a.missing {
		return nil
	}
	return &a.total
}
func (a *capacityBytes) include(c *capacityMath, count uint64, value *uint64) {
	if value == nil {
		a.missing = true
		return
	}
	a.total = c.add(a.total, c.mul(count, *value))
}
func (a *capacityBytes) join(c *capacityMath, count uint64, b capacityBytes) {
	if count == 0 {
		return
	}
	a.missing = a.missing || b.missing
	a.include(c, count, &b.total)
}

func calculateCapacity(o capacityOptions) (capacityReport, error) {
	r := capacityReport{Format: "sahara-capacity-plan-v1", Decision: "within_model", Options: o,
		Changes: map[string]uint64{}, Findings: []capacityIssue{}, CheckpointLimit: maxRetentionDatabase,
		Formula: []string{
			"每节点每通道，断线积压 = 向上取整(每小时条数 × 断线秒数 ÷ 3600) + 额外突发。",
			"中心重叠情形 = 节点数 × (每小时条数 × 24 × 留存天数 + 清理滞后新增 + 额外突发 + 断线积压)。",
			"每卷已知用量 = 对应条数 × 实测每条增量，加明确提供的固定量。最低整 MiB = 向下取整(已知用量 ÷ 1048576) + 保留线 + 1。",
		},
		Notes: []string{
			"同类节点同时达到最忙单节点负载。未列通道不计。保留期内和断线期各计一次额外突发，积压与在线记录可能重叠。",
			"新中心按全部节点首次注册计算。已撤销但仍在库的节点也占注册名额。",
			"实测均值不能约束长尾。未额外计入的初始库、保护中的证据、审计长期增长、通知、日志、SQLite 空页及 WAL 高峰须另测。",
			"不假设压缩、去重或及时回收空间。输入磁盘预算不能证明卷独立或实际可用。未验证吞吐、限速、重传进度、硬件和恢复。",
		},
	}
	var c capacityMath
	var ordinary, agent, life uint64
	center := capacityBytes{total: c.mul(o.ControllerBase, capacityMiB)}
	queue := capacityBytes{total: c.mul(o.NodeBase, capacityMiB)}
	present := map[string]bool{}
	var drain uint64
	for _, v := range o.loads {
		present[v.Lane] = true
		l := capacityLane{capacityLoad: v}
		l.Base = c.mul(v.PerHour, uint64(24*o.Days))
		l.Lag = c.during(v.PerHour, o.Lag)
		l.Backlog = c.add(c.during(v.PerHour, o.Offline), v.Burst)
		l.Peak = c.add(l.Base, l.Lag, v.Burst, l.Backlog)
		l.PeakAll = c.mul(o.Nodes, l.Peak)
		if o.Drain != 0 {
			n := c.add(l.Backlog, c.during(v.PerHour, o.Drain), v.Burst)
			l.Drain = &n
			drain = c.add(drain, c.mul(n, o.Nodes))
		}
		switch v.Lane {
		case "agent":
			l.Outbox = "agent-outbox.db"
			agent = l.PeakAll
		case "ssh-lifecycle":
			l.Outbox = "terminal-outbox.db"
			life = l.Peak
		default:
			l.Outbox = "outbox.db"
			if v.Lane == "terminal" {
				l.Outbox = "terminal-outbox.db"
			}
			ordinary = c.add(ordinary, l.PeakAll)
		}
		center.include(&c, l.PeakAll, v.Center)
		queue.include(&c, l.Backlog, v.Queue)
		if v.Center == nil {
			r.issue("unknown", "control_bytes_missing", v.Lane, "补充受控样本的中心每条磁盘增量，不能以请求长度代替")
		}
		if v.Queue == nil {
			r.issue("unknown", "queue_bytes_missing", v.Lane, "补充同通道的每条离线队列磁盘增量")
		}
		r.Lanes = append(r.Lanes, l)
	}
	if o.Drain != 0 {
		r.Drain = &drain
		r.Formula = append(r.Formula, "排空目标确认条数 = 积压 + 排空时段正常新增 + 又一次突发。只给出时间窗内所需数量。")
	}
	if o.ArchiveRequired && !o.LagExplicit {
		center.missing = true
		r.issue("unknown", "archive_schedule_missing", "control", "先归档模式停用自动清理，请以最大维护间隔和实际延误设置 --cleanup-lag。当前仅列 1 分钟情形")
	}
	if o.Layout == "fleet" {
		for _, name := range []string{"sensor", "terminal", "ssh-lifecycle"} {
			if !present[name] {
				center.missing = true
				queue.missing = true
				r.Drain = nil
				r.issue("unknown", "fleet_channel_missing", name, "固定双角色设备需补齐该通道的工作量")
			}
		}
	} else if present["terminal"] && !present["ssh-lifecycle"] && !o.LifecycleOff {
		center.missing = true
		queue.missing = true
		r.Drain = nil
		r.issue("unknown", "lifecycle_missing", "terminal", "默认开启 SSH 生命周期，请提供 --ssh-lifecycle 或明确计划停用 --no-ssh-lifecycle")
	}
	if present["agent"] {
		r.Notes = append(r.Notes, "Agent 待送达与死信分开限额。死信积压、复核和隔离副本须另计。")
	}
	if !o.LagExplicit && !o.ArchiveRequired {
		r.Notes = append(r.Notes, "清理滞后按默认一分钟维护周期试算，实际延误和保护期可能更长。")
	}
	r.limits(o, ordinary, agent, life, &c)
	r.Control, r.Queue = center.complete(), queue.complete()
	r.disks(o, center, queue, &c)
	if c.failed {
		return capacityReport{}, errCapacitySize
	}
	return r, nil
}

func (r *capacityReport) disks(o capacityOptions, control, node capacityBytes, c *capacityMath) {
	main := control
	controlReserve := max(o.MinFree, uint64(o.cfg.MinimumDiskMB))
	nodeReserve := max(o.MinFree, uint64(o.NodeFloor))
	mainReserve := controlReserve
	if o.Layout == "shared" {
		main.join(c, o.Nodes, node)
		mainReserve = max(mainReserve, nodeReserve)
	}
	if o.Keep > 0 {
		r.BackupCopies = o.Keep + 2
		r.Formula = append(r.Formula, "检查点卷峰值按在线控制数据等量 × (保留份数 + 新快照 1 份 + 试恢复 1 份) 估算。")
		r.Notes = append(r.Notes, "单份检查点按控制库等量估算。核验限额作用于实际数据库文件，另存人员库、整套归档及未轮替旧文件须另算。")
		if control.total > uint64(maxRetentionDatabase) {
			r.issue("adjust", "checkpoint_size_risk", "checkpoint", "估算单份超过 8 GiB 核验上限。实测独立快照文件，重新规划留存与备份范围")
		}
		if !o.SeparateBackup {
			main.join(c, r.BackupCopies, control)
		}
	} else {
		r.Notes = append(r.Notes, "未预算检查点。--backups 0 不对应 checkpoint --keep 0，后者会保留全部。")
	}
	if o.Replicas != 0 {
		r.Notes = append(r.Notes, "同步副本按独立卷等量估算。配对中心不能使用独立中心整套停机快照。")
	}
	add := func(area string, available *uint64, v capacityBytes, floor uint64) {
		d := capacityVolume{Area: area, Available: available, Partial: v.total, Peak: v.complete(), Reserve: floor, Minimum: c.add(v.total/capacityMiB, floor, 1), State: "within_model"}
		if available == nil {
			d.State = "unknown"
			r.issue("unknown", "volume_budget_missing", area, "填写该卷安装前可分配的净 MiB 预算")
		} else if *available < d.Minimum {
			d.State = "blocked"
			r.issue("blocked", "volume_shortfall", area, fmt.Sprintf("仅已知部分已至少缺 %d MiB，需增加该卷预算或减少负载后重算", d.Minimum-*available))
		} else if v.missing {
			d.State = "unknown"
		}
		r.Volumes = append(r.Volumes, d)
	}
	add("primary", o.disk, main, mainReserve)
	if o.Layout != "shared" {
		add("each_node", o.nodeDisk, node, nodeReserve)
	}
	if o.Replicas == 1 {
		add("replica", o.replicaDisk, control, controlReserve)
	}
	if o.SeparateBackup {
		var b capacityBytes
		b.join(c, r.BackupCopies, control)
		add("checkpoints", o.backupDisk, b, o.MinFree)
	}
}
