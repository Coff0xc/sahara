package app

import (
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/canonical"
)

type sitesReport struct {
	Format    string            `json:"format"`
	Generated time.Time         `json:"generated_at"`
	OK        int               `json:"ok"`
	Warning   int               `json:"warning"`
	Critical  int               `json:"critical"`
	Unknown   int               `json:"unknown"`
	Sites     []siteObservation `json:"sites"`
}
type siteObservation struct {
	Alias     string          `json:"alias"`
	Status    string          `json:"status"`
	Issues    []string        `json:"issues"`
	ElapsedMS int64           `json:"elapsed_ms"`
	Snapshot  *observedCenter `json:"snapshot"`
}
type observedCenter struct {
	Checked      int64             `json:"checked_at"`
	TLSExpiry    int64             `json:"endpoint_leaf_expires"`
	Ready        bool              `json:"storage_ready"`
	Readable     bool              `json:"primary_readable"`
	PrimaryFree  *int64            `json:"primary_free_bytes"`
	Minimum      int64             `json:"minimum_free_bytes"`
	Replica      bool              `json:"replica_configured"`
	ReplicaReady bool              `json:"replica_ready"`
	ReplicaFree  *int64            `json:"replica_free_bytes"`
	Backup       string            `json:"backup_state"`
	Verified     int64             `json:"backup_verified_at,omitempty"`
	Archive      bool              `json:"archive_required"`
	Readings     *observedReadings `json:"readings"`
}
type observedReadings struct {
	Ordinary siteQuota `json:"ordinary"`
	Agent    siteQuota `json:"agent"`
	SSH      siteQuota `json:"ssh_lifecycle"`
	Offline  int64     `json:"offline_nodes"`
	Paused   int64     `json:"paused_nodes"`
	Dead     int64     `json:"dead_letters"`
	Failed   int64     `json:"retraction_failed"`
	Fresh    int64     `json:"fresh_collectors"`
	Stale    int64     `json:"stale_collectors"`
	Unknown  int64     `json:"unknown_collectors"`
	Full     *int64    `json:"full_lanes"`
	Pending  *int64    `json:"pending_observed"`
}
type siteQuota struct {
	Used      int64 `json:"retained"`
	Limit     int64 `json:"capacity"`
	Remaining int64 `json:"remaining"`
}

// Decode exact, required names without exporting dynamic node identifiers,
// remote error text, network addresses or future response extensions.
type siteObject map[string]json.RawMessage

func (v siteObject) read(name string, out any) bool {
	data, present := v[name]
	return present && string(data) != "null" && json.Unmarshal(data, out) == nil
}
func (v siteObject) nullable(name string, out **int64) bool {
	data, present := v[name]
	return present && json.Unmarshal(data, out) == nil && (*out == nil || **out >= 0)
}
func (v siteObject) counts(out map[string]*int64) bool {
	for name, n := range out {
		if !v.read(name, n) || *n < 0 || *n > 1<<40 {
			return false
		}
	}
	return true
}
func (v siteObject) quota(name string, q *siteQuota) bool {
	var quota siteObject
	return v.read(name, &quota) && quota.counts(map[string]*int64{"retained": &q.Used, "capacity": &q.Limit, "remaining": &q.Remaining}) && q.Limit > 0 && q.Remaining == max(int64(0), q.Limit-q.Used)
}

func (v siteObject) readings() (*observedReadings, bool) {
	raw, ok := v["readings"]
	if !ok {
		return nil, false
	}
	if string(raw) == "null" {
		return nil, true
	}
	var data, queues siteObject
	r := &observedReadings{}
	var pending, full int64
	if json.Unmarshal(raw, &data) != nil || !data.quota("ordinary", &r.Ordinary) || !data.quota("agent", &r.Agent) || !data.quota("ssh_lifecycle", &r.SSH) ||
		!data.counts(map[string]*int64{"offline_nodes": &r.Offline, "paused_nodes": &r.Paused, "dead_letters": &r.Dead, "retraction_failed": &r.Failed}) ||
		!data.read("queues", &queues) || !queues.counts(map[string]*int64{"fresh": &r.Fresh, "stale": &r.Stale, "unknown": &r.Unknown, "full_lanes": &full, "pending": &pending}) {
		return nil, false
	}
	active := r.Fresh + r.Stale + r.Unknown
	if active%2 != 0 || r.Offline > active/2 || r.Paused > active/2 || full > 2*r.Fresh || full > pending || r.Fresh == 0 && pending > 0 {
		return nil, false
	}
	if r.Fresh > 0 {
		r.Pending, r.Full = &pending, &full
	}
	return r, true
}

func summarizeCenter(raw []byte, now, expires time.Time) siteObservation {
	fail := func(issue string) siteObservation { return siteObservation{Status: "unknown", Issues: []string{issue}} }
	invalid := func() siteObservation { return fail("invalid_response") }
	var response, storage, backup siteObject
	snapshot := &observedCenter{TLSExpiry: expires.Unix()}
	if !utf8.Valid(raw) || canonical.ValidateUniqueJSONKeys(raw) != nil || json.Unmarshal(raw, &response) != nil ||
		!response.read("checked_at", &snapshot.Checked) || !response.read("retention_archive_required", &snapshot.Archive) ||
		!response.read("storage", &storage) || !storage.read("ready", &snapshot.Ready) || !storage.read("primary_readable", &snapshot.Readable) ||
		!storage.read("replica_configured", &snapshot.Replica) || !storage.read("replica_ready", &snapshot.ReplicaReady) ||
		!storage.nullable("primary_free_bytes", &snapshot.PrimaryFree) || !storage.nullable("replica_free_bytes", &snapshot.ReplicaFree) ||
		!storage.read("minimum_free_bytes", &snapshot.Minimum) || snapshot.Minimum < 0 ||
		!response.read("control_backup", &backup) || !backup.read("state", &snapshot.Backup) {
		return invalid()
	}
	if snapshot.Checked < now.Add(-2*time.Minute).Unix() || snapshot.Checked > now.Add(30*time.Second).Unix() {
		return fail("stale_sample")
	}
	if !expires.After(now) {
		return fail("tls_untrusted")
	}
	if !snapshot.Replica && (snapshot.ReplicaReady || snapshot.ReplicaFree != nil) || snapshot.Ready && (!snapshot.Readable || snapshot.PrimaryFree == nil || *snapshot.PrimaryFree < snapshot.Minimum ||
		snapshot.Replica && (!snapshot.ReplicaReady || snapshot.ReplicaFree == nil || *snapshot.ReplicaFree < snapshot.Minimum)) {
		return invalid()
	}
	switch snapshot.Backup {
	case "recorded":
		if !backup.read("verified_at", &snapshot.Verified) || snapshot.Verified <= 0 || snapshot.Verified > snapshot.Checked {
			return invalid()
		}
	case "unknown", "unreported":
		if _, present := backup["verified_at"]; present {
			return invalid()
		}
	default:
		return invalid()
	}
	readings, ok := response.readings()
	if !ok {
		return invalid()
	}
	snapshot.Readings = readings
	r := siteObservation{Status: "ok", Issues: []string{}, Snapshot: snapshot}
	add := func(level, code string) {
		if r.Status == "ok" || level == "critical" || level == "unknown" && r.Status != "critical" {
			r.Status = level
		}
		r.Issues = append(r.Issues, code)
	}
	if !snapshot.Ready {
		if snapshot.Replica && !snapshot.ReplicaReady {
			add("critical", "replica_unavailable")
		}
		if snapshot.PrimaryFree != nil && *snapshot.PrimaryFree < snapshot.Minimum || snapshot.ReplicaFree != nil && *snapshot.ReplicaFree < snapshot.Minimum {
			add("critical", "disk_pressure")
		}
		if !snapshot.Readable || snapshot.PrimaryFree == nil || len(r.Issues) == 0 {
			add("critical", "storage_unavailable")
		}
	}
	if expires.Sub(now) <= 14*24*time.Hour {
		add("warning", "tls_soon")
	}
	if snapshot.Backup != "recorded" {
		add("warning", "backup_unconfirmed")
	} else if snapshot.Verified < snapshot.Checked-7*86400 {
		add("warning", "backup_stale")
	}
	if readings == nil {
		add("unknown", "query_failed")
		return r
	}
	for _, c := range []struct {
		q    siteQuota
		name string
	}{{readings.Ordinary, "events"}, {readings.SSH, "ssh"}, {readings.Agent, "agent"}} {
		if c.q.Remaining == 0 {
			add("critical", c.name+"_full")
		} else if c.q.Used*5 >= c.q.Limit*4 {
			add("warning", c.name+"_high")
		}
	}
	if snapshot.Archive {
		add("warning", "archive_required")
	}
	if readings.Fresh+readings.Stale+readings.Unknown == 0 {
		add("warning", "no_collectors")
	}
	if readings.Offline > 0 {
		add("warning", "offline")
	}
	if readings.Paused > 0 {
		add("warning", "paused")
	}
	if readings.Unknown+readings.Stale > 0 {
		add("warning", "queue_incomplete")
	}
	if readings.Full != nil && *readings.Full > 0 {
		add("critical", "queue_full")
	}
	if readings.Pending != nil && *readings.Pending > 0 {
		add("warning", "pending")
	}
	if readings.Dead+readings.Failed > 0 {
		add("warning", "notification_failed")
	}
	return r
}

var siteLabels = map[string]string{
	"ok": "正常", "warning": "关注", "critical": "严重", "unknown": "未核验",
	"token_invalid": "监控凭据文件不可用", "ca_invalid": "根证书不可用", "timeout": "采样超时", "tls_untrusted": "证书核验失败", "unavailable": "中心不可用",
	"redirect_refused": "已拒绝跳转", "authorization_denied": "中心拒绝授权", "rate_limited": "请求受限", "role_unconfirmed": "未确认监控身份",
	"invalid_response": "响应不合规", "config_invalid": "配置无效", "stale_sample": "样本过期或时钟异常", "storage_unavailable": "主库未就绪",
	"replica_unavailable": "副本未就绪", "disk_pressure": "磁盘低于阈值", "tls_soon": "服务证书将在 14 天内到期",
	"backup_unconfirmed": "缺少有效试恢复记录", "backup_stale": "试恢复已超过 7 天", "query_failed": "运行读数缺失",
	"events_full": "普通事件已满", "events_high": "普通事件达 80%", "agent_full": "Agent 事件已满", "agent_high": "Agent 事件达 80%",
	"ssh_full": "SSH 生命周期已满", "ssh_high": "SSH 生命周期达 80%", "archive_required": "需先归档再手动清理",
	"no_collectors": "无活跃采集角色", "offline": "有离线节点", "paused": "有暂停节点", "queue_incomplete": "队列样本不全",
	"queue_full": "队列已满", "pending": "有待送达记录", "notification_failed": "通知有死信或撤回失败",
}

func siteLabel(name string) string {
	if s, ok := siteLabels[name]; ok {
		return s
	}
	return "未核验"
}
func (s siteObservation) details() string {
	if len(s.Issues) == 0 {
		return "本次采样未见异常"
	}
	labels := make([]string, len(s.Issues))
	for i, code := range s.Issues {
		labels[i] = siteLabel(code)
	}
	return strings.Join(labels, "，")
}
