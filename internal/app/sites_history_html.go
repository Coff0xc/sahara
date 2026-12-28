package app

import (
	"bytes"
	"fmt"
	"html/template"
	"strconv"
	"strings"
	"time"
)

var historyLabels = map[string][2]string{
	"ok": {"正常", "OK"}, "warning": {"关注", "Warning"}, "critical": {"严重", "Critical"}, "unknown": {"未核验", "Unknown"},
	"missing": {"漏采", "Missing"}, "awaiting": {"等待首次采样", "Awaiting the first sample"},
	"baseline": {"起点", "Baseline"}, "after_gap": {"漏采后首次读数", "After a gap"}, "after_unknown": {"重新获得读数", "Visible again"},
	"unverified": {"未核验", "Not verified"}, "version_unknown": {"版本未确认", "Version unconfirmed"},
	"version_changed": {"版本或架构变化", "Version or schema changed"}, "clock_unconfirmed": {"中心时间未前进", "Center clock did not advance"},
	"limited": {"仅部分可比", "Partial comparison"}, "observed_clear": {"本次转为正常", "Observed return to OK"},
	"steady_ok": {"连续正常读数", "Consecutive OK readings"}, "new_issue": {"新异常", "New issue"},
	"improved": {"严重转为关注", "Critical to warning"}, "worsened": {"关注转为严重", "Warning to critical"}, "ongoing": {"仍需关注", "Still needs review"},
	"storage_policy_changed": {"存储配置变化", "Storage configuration changed"}, "quota_changed": {"配额调整", "Quota changed"},
	"queue_unconfirmed": {"队列范围或数据不全", "Queue coverage incomplete"}, "collectors_changed": {"采集范围或队列容量变化", "Collector set or queue size changed"},
	"heartbeat_overlap": {"心跳可能重复", "Overlapping heartbeats"}, "ready_again": {"存储重新就绪", "Storage ready again"},
	"no_longer_ready": {"存储不再就绪", "Storage no longer ready"}, "not_comparable": {"不可比", "Not comparable"},
}

func (o historyOptions) label(code string) string {
	if v, ok := historyLabels[code]; ok {
		return o.text(v[0], v[1])
	}
	if o.language == "en" {
		return strings.ReplaceAll(code, "_", " ")
	}
	return siteLabel(code)
}
func (o historyOptions) labels(codes []string) string {
	labels := make([]string, len(codes))
	for i, c := range codes {
		labels[i] = o.label(c)
	}
	return strings.Join(labels, o.text("、", ", "))
}
func historyStamp(sec int64) string { return time.Unix(sec, 0).UTC().Format("2006-01-02 15:04:05") }
func historyCount(n *int64) string {
	if n == nil {
		return "—"
	}
	return strconv.FormatInt(*n, 10)
}
func historySpace(n *int64) string {
	if n == nil {
		return "—"
	}
	if *n >= 1<<30 || *n <= -(1<<30) {
		return fmt.Sprintf("%.2f GiB", float64(*n)/(1<<30))
	}
	if *n >= 1<<20 || *n <= -(1<<20) {
		return fmt.Sprintf("%.2f MiB", float64(*n)/(1<<20))
	}
	return historyCount(n) + " B"
}
func historyChange(n *int64, space bool) string {
	if n == nil {
		return "—"
	}
	prefix := ""
	if *n > 0 {
		prefix = "+"
	}
	if space {
		return prefix + historySpace(n)
	}
	return prefix + historyCount(n)
}

func (o historyOptions) htmlReport(r historyReport) ([]byte, error) {
	t, err := template.New("history").Funcs(template.FuncMap{
		"t": o.text, "label": o.label, "labels": o.labels, "stamp": historyStamp,
		"instant": func(t time.Time) string { return historyStamp(t.Unix()) + " UTC" },
		"count":   historyCount, "space": historySpace,
		"delta": func(d *historyDelta, name string) string {
			if d == nil {
				return "—"
			}
			switch name {
			case "primary":
				return historyChange(d.Primary, true)
			case "replica":
				return historyChange(d.Replica, true)
			case "ordinary":
				return historyChange(d.Ordinary, false)
			case "agent":
				return historyChange(d.Agent, false)
			case "ssh":
				return historyChange(d.SSH, false)
			case "pending":
				return historyChange(d.Pending, false)
			case "dead":
				return historyChange(d.Dead, false)
			}
			return "—"
		},
	}).Parse(historyPage)
	if err != nil {
		return nil, err
	}
	var data bytes.Buffer
	err = t.Execute(&data, r)
	return data.Bytes(), err
}

const historyPage = `<!doctype html>
<html lang="{{t "zh-CN" "en"}}"><head><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
<meta name="referrer" content="no-referrer"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Sahara · {{t "多中心巡检历史" "Sites history"}}</title>
<style>
*{box-sizing:border-box}body{margin:0;color:#16354a;background:#f2f6f8;font:15px/1.65 system-ui,sans-serif;font-variant-numeric:tabular-nums}
main{max-width:1320px;margin:auto;padding:32px 24px}header,article,aside{border:1px solid #d3e1e6;border-radius:14px;padding:22px 24px;margin-bottom:18px;background:white;min-width:0}
header{background:#123443;color:white}h1,h2,p{margin:0}h1{font-size:27px;line-height:1.4;margin:6px 0 10px}h2{font-size:20px;overflow-wrap:anywhere}b{font-weight:650}small,footer{font-size:13px;color:#4d6572}
header b{color:#90dfce;letter-spacing:.2em}header p{font-size:14px;color:#ddedf1}p+p{margin-top:5px}.head,.legend{display:flex;align-items:center;gap:7px 15px;flex-wrap:wrap}.head{justify-content:space-between}
.legend{font-size:13px;margin:8px 0}.timeline{display:flex;gap:3px;background:#e8eff2;border-radius:5px;padding:4px}.timeline i{display:block;flex:1;height:16px;border-radius:2px}article p{font-size:14px;margin-top:9px}
.ok{color:#106346;--mark:#208063}.warning{color:#855000;--mark:#d9932c}.critical{color:#ad2136;--mark:#c03450}.unknown{color:#485875;--mark:#78869b}.missing{color:#615187;--mark:#c4b6de}
.legend span:before{content:"";display:inline-block;background:var(--mark);width:9px;height:9px;margin-right:5px;border-radius:2px}.timeline i{background:var(--mark)}
.scroll{max-width:100%;overflow:auto;margin-top:15px;border:1px solid #d9e5ea;border-radius:8px}
table{width:100%;min-width:1120px;border-collapse:collapse;text-align:left;font-size:13px}th,td{padding:10px 12px;vertical-align:top;border-bottom:1px solid #e5edf0}thead{background:#f1f6f8}
th:first-child{min-width:162px}td:nth-child(2){min-width:190px;max-width:260px}td small,th small{display:block;overflow-wrap:anywhere;font-weight:400}td small{margin:3px 0}tbody tr:last-child>*{border:0}
aside{font-size:14px}aside strong{color:#8c430c}details{margin-top:12px}summary{cursor:pointer;font-size:14px;color:#0d6079;font-weight:600}footer{padding:6px}
@media(max-width:600px){main{padding:16px 10px}header,article,aside{padding:16px}h1{font-size:22px}.timeline{gap:1px}}
@media print{body{background:white}main{padding:0}article{break-before:auto}.scroll{overflow:visible}table{min-width:0;font-size:9px}td,th,small,td small,th small{min-width:0!important;font-size:9px;padding:2px;overflow-wrap:anywhere}tr{break-inside:avoid}}
</style></head><body><main>
<header><div class="head"><b>SAHARA</b><time>{{instant .Generated}}</time></div><h1>{{t "多中心巡检历史" "Sites history"}}</h1>
<p>{{t "计划范围" "Plan"}}　{{instant .Started}} – {{instant .End}} · {{.Every}} {{t "秒 / 时段" "seconds per slot"}} · {{len .Sites}} {{t "个中心" "centers"}}</p></header>
<aside><div class="head"><b>{{if .Last}}{{t "时段" "Slots"}} {{.First}}–{{.Last}}{{else}}{{t "尚无已结束或已采样的时段" "No completed or sampled slots yet"}}{{end}} · {{t "已记录" "Recorded"}} {{.Recorded}} · {{t "漏采" "Missing"}} {{len .Missing}}</b>
{{if .Review}}<strong>{{t "需要复核" "Review required"}}</strong>{{else}}<b class="ok">{{t "所选窗口内读数正常" "Selected readings OK"}}</b>{{end}}</div>
{{if .Due}}<p>{{t "当前时段仍开放，尚未采样" "Current slot still open and awaiting sampling"}} #{{.Due}}</p>{{end}}
{{if .Closed}}<p>{{t "计划已结束，以下为历史读数。" "Plan closed. All readings are historical."}}</p>{{end}}
{{if .Missing}}<p class="missing">{{t "漏采序号" "Missing slots"}}　{{range .Missing}}#{{.}} {{end}}</p>{{end}}
<p>{{t "按时间从左至右排列。变化量相对于相邻上期，破折号表示缺少读数、未配置或无法直接比较。" "Time runs left to right. Changes compare adjacent slots. A dash means unavailable, unconfigured or not comparable."}}</p></aside>
{{range .Sites}}<article><div class="head"><h2>{{.Alias}}</h2><small>{{t "转为正常" "Observed returns to OK"}} {{.Recovered}} · {{t "存储重新就绪" "Storage ready again"}} {{.StorageRestored}}</small></div>
<div class="legend"><span class="ok">{{label "ok"}} {{.OK}}</span><span class="warning">{{label "warning"}} {{.Warning}}</span><span class="critical">{{label "critical"}} {{.Critical}}</span><span class="unknown">{{label "unknown"}} {{.Unknown}}</span><span class="missing">{{label "missing"}} {{len $.Missing}}</span></div>
{{if .Points}}<div class="timeline" aria-hidden="true">{{range .Points}}<i class="{{.Status}}" title="#{{.Slot}} · {{label .Status}}"></i>{{end}}</div>
<div class="scroll" tabindex="0" role="region" aria-label="{{.Alias}} · {{t "时段明细，可横向滚动" "Observations, scroll for details"}}"><table><thead><tr>
<th>{{t "时段起点" "Slot start"}} · UTC<small>{{t "采样时间 / 版本" "Sample time / version"}}</small></th>
<th>{{t "状态和前后变化" "Status and changes"}}</th>
<th>{{t "主库 / 副本剩余空间" "Free space, primary / replica"}}</th>
<th>{{t "普通事件" "Events"}}<small>{{t "留存 / 上限" "Retained / limit"}}</small></th>
<th>Agent<small>{{t "留存 / 上限" "Retained / limit"}}</small></th>
<th>{{t "SSH 生命周期" "SSH lifecycle"}}<small>{{t "留存 / 上限" "Retained / limit"}}</small></th>
<th>{{t "待送达" "Pending"}}<small>{{t "新鲜 / 过期 / 未报" "Fresh / stale / absent"}}</small></th>
<th>{{t "通知死信" "Dead letters"}}</th></tr></thead><tbody>
{{range .Points}}{{$change:=.Change}}<tr><th scope="row">#{{.Slot}} <small>{{stamp .Scheduled}}</small>
{{if .Sampled}}<small>{{stamp .Sampled}}</small>{{end}}{{if .Version}}<small>{{.Version}} · {{t "架构" "schema"}} {{.Schema}}</small>{{end}}</th>
<td><b class="{{.Status}}">{{label .Status}}</b> · {{label .Transition}}{{if .Issues}}<small>{{labels .Issues}}</small>{{end}}{{if .Limits}}<small>{{labels .Limits}}</small>{{end}}
{{with .Change}}{{if eq .Storage "ready_again"}}<small>{{label .Storage}}</small>{{end}}{{if .Cleared}}<small>{{t "本次未见" "No longer observed"}} · {{labels .Cleared}}</small>{{end}}{{end}}</td>
{{with .Snapshot}}<td>{{space .PrimaryFree}}<small>Δ {{delta $change "primary"}}</small>{{if .Replica}}{{space .ReplicaFree}}<small>Δ {{delta $change "replica"}}</small>{{end}}</td>
{{with .Readings}}<td>{{.Ordinary.Used}} / {{.Ordinary.Limit}}<small>Δ {{delta $change "ordinary"}}</small></td>
<td>{{.Agent.Used}} / {{.Agent.Limit}}<small>Δ {{delta $change "agent"}}</small></td><td>{{.SSH.Used}} / {{.SSH.Limit}}<small>Δ {{delta $change "ssh"}}</small></td>
<td>{{count .Pending}}<small>Δ {{delta $change "pending"}}</small><small>{{.Fresh}} / {{.Stale}} / {{.Unknown}}</small></td>
<td>{{.Dead}}<small>Δ {{delta $change "dead"}}</small></td>{{else}}<td colspan="5">{{t "未采到运行读数" "No operational readings"}}</td>{{end}}
{{else}}<td colspan="6">—</td>{{end}}</tr>{{end}}</tbody></table></div>
{{else}}<p>{{label "awaiting"}}</p>{{end}}</article>{{end}}
<footer>{{t "本地离线报告。转为正常只表示相邻可比读数从异常变为正常。漏采或未核验不能视为故障或恢复。可用空间按卷计算，留存差受清理影响，待送达只计新鲜上报。版本来自服务声明。无法证明持续在线、故障时长、备份完整性或可切换性。" "Local offline report. A return to OK requires adjacent comparable readings. Missing or unknown observations do not establish outages or recoveries. Free space covers a volume. Cleanup affects retained counts. Pending counts use fresh reports only. Versions are server statements. This cannot establish uptime, outage duration, backup completeness or failover readiness."}}</footer>
</main></body></html>`
