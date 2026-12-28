package app

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
)

const capacityUsage = `sahara capacity-plan --offline 30m --disk-mib M --sensor RATE,BURST,CONTROL,QUEUE [--json]
  [--terminal RATE,BURST,CONTROL,QUEUE] [--ssh-lifecycle RATE,BURST,CONTROL,QUEUE] [--agent RATE,BURST,CONTROL,QUEUE]
  [--layout shared|split|fleet] [--nodes N] [--node-disk-mib M] [--replicas 0|1] [--replica-disk-mib M]
  [--backups K] [--backup-disk-mib M] [--control-base-mib M] [--node-base-mib M] [--min-free-mib M] [--control-min-free-mib M] [--node-min-free-mib M]
  [--retention-days D] [--cleanup-lag 1m] [--archive-required] [--no-ssh-lifecycle] [--drain-in 30m]
  [--max-events N] [--max-nodes N] [--spool-limit N] [--ssh-max-events N] [--ssh-per-node N]
每通道输入最忙单节点的每小时条数、额外突发条数、中心和队列每条实测增量字节。未知字节或磁盘预算填 ?。
至少选择一个通道。容量以 MiB 计。shared 共卷，split 分卷，fleet 为固定双角色设备。
不读取路径、环境或数据库，不写配置。仅核对假设下的容量，实际吞吐与恢复需独立实测。`

var (
	errCapacityNumber  = errors.New("capacity-plan 要求规范的非负十进制整数，未知字节或可用空间填 ?")
	errCapacitySize    = errors.New("capacity-plan 数值超出精确整数范围，请核对事件单位、时长和磁盘单位")
	errCapacityOptions = errors.New("capacity-plan 参数缺失、重复或互相冲突，请查看 capacity-plan --help")
	errCapacityScope   = errors.New("capacity-plan 需要明确的布局、正整数节点数、断线时长和至少一个事件通道")
	errCapacityTime    = errors.New("capacity-plan 时长须为 1 秒至 365 天的整秒，清理滞后至少 1 分钟")
	errCapacityUnmet   = errors.New("容量目标存在未解决项，请按报告核对数据和配置")
)

type capacityLoad struct {
	Lane    string  `json:"lane"`
	PerHour uint64  `json:"events_per_hour_per_node"`
	Burst   uint64  `json:"extra_burst_per_node"`
	Center  *uint64 `json:"control_bytes_per_event"`
	Queue   *uint64 `json:"outbox_bytes_per_event"`
}

type capacityOptions struct {
	Layout                                  string `json:"layout"`
	Nodes                                   uint64 `json:"nodes"`
	Offline                                 uint64 `json:"offline_seconds"`
	Drain                                   uint64 `json:"drain_seconds,omitempty"`
	Lag                                     uint64 `json:"cleanup_lag_seconds"`
	LagExplicit                             bool   `json:"cleanup_lag_explicit"`
	ArchiveRequired                         bool   `json:"archive_required"`
	Days                                    int    `json:"retention_days"`
	Replicas                                uint64 `json:"replicas"`
	Keep                                    uint64 `json:"retained_checkpoints"`
	SeparateBackup                          bool   `json:"separate_backup_volume"`
	ControllerBase                          uint64 `json:"extra_control_base_mib"`
	NodeBase                                uint64 `json:"extra_node_base_mib"`
	MinFree                                 uint64 `json:"minimum_free_mib"`
	LifecycleOff                            bool   `json:"ssh_lifecycle_disabled"`
	ServiceFloor                            int    `json:"service_minimum_disk_mib"`
	NodeFloor                               int    `json:"node_minimum_disk_mib"`
	loads                                   []capacityLoad
	disk, nodeDisk, replicaDisk, backupDisk *uint64
	cfg                                     config.Config
	asJSON                                  bool
}

func capacityInteger(raw string) (uint64, error) {
	n, err := strconv.ParseUint(raw, 10, 53)
	if err != nil || strconv.FormatUint(n, 10) != raw {
		return 0, errCapacityNumber
	}
	return n, nil
}

func capacityValue(raw string) (*uint64, error) {
	if raw == "?" {
		return nil, nil
	}
	n, err := capacityInteger(raw)
	if err != nil || n == 0 {
		return nil, errCapacityNumber
	}
	return &n, nil
}

func parseCapacityLoad(name, raw string) (capacityLoad, error) {
	v := capacityLoad{Lane: name}
	fields := strings.SplitN(raw, ",", 5)
	if len(fields) != 4 {
		return v, errCapacityOptions
	}
	var err error
	if v.PerHour, err = capacityInteger(fields[0]); err != nil {
		return v, err
	}
	if v.Burst, err = capacityInteger(fields[1]); err != nil || v.Burst == 0 && v.PerHour == 0 {
		return v, errCapacityNumber
	}
	if v.Center, err = capacityValue(fields[2]); err != nil {
		return v, err
	}
	v.Queue, err = capacityValue(fields[3])
	return v, err
}

func parseCapacityPlan(args []string) (capacityOptions, error) {
	defaults := config.Defaults()
	o := capacityOptions{Layout: "shared", Nodes: 1, Lag: 60, MinFree: 256, NodeFloor: defaults.MinimumDiskMB, cfg: defaults}
	fs := flag.NewFlagSet("capacity-plan", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	values := map[string]string{}
	var problem error
	register := func(key string, boolean bool, f func(string) error) {
		bind := fs.Func
		if boolean {
			bind = fs.BoolFunc
		}
		bind(key, "", func(v string) error {
			if values[key] != "" || v == "" || boolean && v != "true" {
				return errCapacityOptions
			}
			values[key] = v
			problem = f(v)
			return problem
		})
	}
	register("layout", false, func(v string) error { o.Layout = v; return nil })
	for name, target := range map[string]*uint64{"nodes": &o.Nodes, "backups": &o.Keep, "replicas": &o.Replicas, "min-free-mib": &o.MinFree,
		"control-base-mib": &o.ControllerBase, "node-base-mib": &o.NodeBase} {
		register(name, false, func(v string) error { n, err := capacityInteger(v); *target = n; return err })
	}
	for name, target := range map[string]**uint64{"disk-mib": &o.disk, "node-disk-mib": &o.nodeDisk, "backup-disk-mib": &o.backupDisk, "replica-disk-mib": &o.replicaDisk} {
		register(name, false, func(v string) error {
			if v == "?" {
				return nil
			}
			n, err := capacityInteger(v)
			*target = &n
			return err
		})
	}
	for name, target := range map[string]*int{"retention-days": &o.cfg.RetentionDays, "max-events": &o.cfg.MaxEvents, "max-nodes": &o.cfg.MaxNodes,
		"control-min-free-mib": &o.cfg.MinimumDiskMB,
		"node-min-free-mib":    &o.NodeFloor,
		"spool-limit":          &o.cfg.SpoolLimit, "ssh-max-events": &o.cfg.SSHLifecycleMaxEvents, "ssh-per-node": &o.cfg.SSHLifecycleMaxEventsPerNode} {
		register(name, false, func(v string) error {
			n, err := capacityInteger(v)
			if err != nil || n > 1<<31-1 {
				return errCapacityNumber
			}
			*target = int(n)
			return nil
		})
	}
	for name, target := range map[string]*uint64{"offline": &o.Offline, "drain-in": &o.Drain, "cleanup-lag": &o.Lag} {
		register(name, false, func(v string) error {
			d, err := time.ParseDuration(v)
			if err != nil || d < time.Second || d > 365*24*time.Hour || d%time.Second != 0 || name == "cleanup-lag" && d < time.Minute {
				return errCapacityTime
			}
			*target = uint64(d / time.Second)
			return nil
		})
	}
	lanes := []string{"sensor", "terminal", "ssh-lifecycle", "agent"}
	for _, name := range lanes {
		register(name, false, func(string) error { return nil })
	}
	register("no-ssh-lifecycle", true, func(string) error { o.LifecycleOff = true; return nil })
	register("json", true, func(string) error { o.asJSON = true; return nil })
	register("archive-required", true, func(string) error { o.ArchiveRequired = true; return nil })
	if fs.Parse(args) != nil || fs.NArg() != 0 {
		if problem != nil {
			return o, problem
		}
		return o, errCapacityOptions
	}
	for _, name := range lanes {
		if values[name] != "" {
			load, err := parseCapacityLoad(name, values[name])
			if err != nil {
				return o, err
			}
			o.loads = append(o.loads, load)
		}
	}
	o.Days = o.cfg.RetentionDays
	o.ServiceFloor = o.cfg.MinimumDiskMB
	o.SeparateBackup = values["backup-disk-mib"] != ""
	o.LagExplicit = values["cleanup-lag"] != ""
	if o.Layout != "shared" && o.Layout != "split" && o.Layout != "fleet" || o.Nodes == 0 || o.Offline == 0 || len(o.loads) == 0 {
		return o, errCapacityScope
	}
	if o.LifecycleOff && (o.Layout == "fleet" || values["ssh-lifecycle"] != "" || values["terminal"] == "") ||
		o.Layout == "shared" && values["node-disk-mib"] != "" || o.Layout == "fleet" && (values["spool-limit"] != "" || values["agent"] != "" || values["node-min-free-mib"] != "") ||
		o.Replicas > 1 || o.Replicas == 0 && values["replica-disk-mib"] != "" || o.Keep > 1000 || o.Keep == 0 && o.SeparateBackup ||
		o.MinFree > 1<<40 { // same supported patrol threshold as storage.Thresholds.Validate
		return o, errCapacityOptions
	}
	if err := o.cfg.Validate(); err != nil {
		return o, fmt.Errorf("capacity-plan 配额无效，%w", err)
	}
	return o, nil
}

func runCapacityPlan(args []string, stdout io.Writer) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		_, err := fmt.Fprintln(stdout, capacityUsage)
		return err
	}
	o, err := parseCapacityPlan(args)
	if err != nil {
		return err
	}
	r, err := calculateCapacity(o)
	if err != nil {
		return err
	}
	if o.asJSON {
		err = json.NewEncoder(stdout).Encode(r)
	} else {
		err = r.write(stdout)
	}
	if err != nil {
		return err
	}
	if r.Decision != "within_model" {
		return errCapacityUnmet
	}
	return nil
}
