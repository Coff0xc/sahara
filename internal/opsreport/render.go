package opsreport

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"strconv"
	"strings"
	"time"
)

func Render(r Report, format string) ([]byte, error) {
	return RenderLanguage(r, format, "zh")
}

// RenderLanguage keeps the existing JSON identifiers and numeric values.
func RenderLanguage(r Report, format, language string) ([]byte, error) {
	if language == "en" {
		var err error
		r, err = englishReport(r)
		if err != nil {
			return nil, err
		}
	} else if language != "zh" {
		return nil, errors.New("unknown report language")
	}
	switch format {
	case "json":
		return json.MarshalIndent(r, "", "  ")
	case "html":
		var out bytes.Buffer
		err := htmlReport.Execute(&out, reportPage{Report: r, English: language == "en"})
		return out.Bytes(), err
	default:
		return nil, errors.New("unknown report format")
	}
}

type reportPage struct {
	Report
	English bool
}

func (p reportPage) Text(zh, en string) string {
	if p.English {
		return en
	}
	return zh
}

func (p reportPage) Sample(count int64, n *int64) string {
	if n == nil {
		return strconv.FormatInt(count, 10)
	}
	if *n == 0 {
		return p.Text("0 / 0（未知）", "0 / 0 (unknown)")
	}
	return fmt.Sprintf(p.Text("%d / %d（%.1f%%）", "%d / %d (%.1f%%)"), count, *n, 100*float64(count)/float64(*n))
}

var htmlReport = template.Must(template.New("operations").Funcs(template.FuncMap{
	"stamp": func(t time.Time) string { return t.Format("2006-01-02 15:04:05 -07:00") },
	"dates": func(d []string) string {
		if len(d) == 0 {
			return "—"
		}
		return strings.Join(d, ", ")
	},
	"hours": func(seconds int64) string { return strconv.FormatFloat(float64(seconds)/3600, 'f', -1, 64) },
	"weekday": func(name string) string {
		return map[string]string{"monday": "一", "tuesday": "二", "wednesday": "三", "thursday": "四",
			"friday": "五", "saturday": "六", "sunday": "日"}[name]
	},
}).Parse(`<!doctype html>
<html lang="{{.Text "zh-CN" "en"}}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
<title>Sahara {{.Text "运营报告" "operations report"}}</title><style>
*{box-sizing:border-box}body{margin:0;background:#f3f6f8;color:#142a3b;font:15px/1.65 system-ui,sans-serif}
main{max-width:980px;margin:auto;padding:28px 16px}header,section{padding:22px;margin:0 0 18px;border:1px solid #dbe3ea;background:white;border-radius:12px}
header{background:#102f42;color:white}h1,h2{margin:0 0 8px}h2{font-size:18px}small{font-weight:500;color:#16615d;margin-left:8px}
p{margin:4px 0}table{width:100%;border-collapse:collapse;font-variant-numeric:tabular-nums}th,td{text-align:right;padding:8px;border-bottom:1px solid #dce3e9}
th{color:#185452;background:#f0f7f6}th:first-child,td:first-child{text-align:left}tr{break-inside:avoid}li{margin-bottom:7px}.scroll{overflow:auto}
@media print{body,header,section{background:white;color:black}main{padding:0}section{border:0;padding:10px}h2{break-after:avoid}.scroll{overflow:visible}}
</style></head><body><main>
<header><p>SAHARA　/　{{.Window.Timezone}}{{if .SiteReference}} · {{.Text "本期站点代号" "Site reference for this period"}} {{.SiteReference}}{{end}}</p><h1>{{.Text "安全运营报告" "Security operations report"}}</h1>
{{with .Window.Calendar}}<p>{{if eq .Period "month"}}{{$.Text "自然月报" "Monthly report"}}{{else if eq .Period "week"}}{{if $.English}}Weekly report · first day {{.WeekStart}}{{else}}自然周报（周{{weekday .WeekStart}}起）{{end}}{{else}}{{$.Text "自然日报" "Daily report"}}{{end}} · {{$.Text "周期已结束" "Complete period"}}</p>{{end}}
<p>{{.Text "本期" "Period"}}　{{stamp .Window.Start}} {{.Text "至" "to"}} {{stamp .Window.End}}{{.Text "（不含终点）" " (exclusive)"}}</p>
<p>{{.Text "对照期" "Previous period"}}　{{stamp .Window.PreviousStart}} {{.Text "至本期开始前" "until the current period began"}}</p>
<p>{{.Text "生成于" "Generated"}} {{stamp .Generated}} · {{.Text "有交互记录" "Days with interactions"}} {{.ObservedDays}} / {{.Window.Days}}{{if .Window.Partial}} · {{.Text "今日尚未结束" "Partial day included"}}{{end}}</p></header>
<section><h2>{{.Text "观察范围" "Coverage and limitations"}}</h2><p>{{.Text "当前配置留存" "Configured retention"}} {{.RetentionDays}} {{.Text "天 · 接纳拒绝次数未知" "days · Admission refusals unknown"}}</p>
<p>{{.Text "全库可见交互" "All retained interactions"}}　{{if .Earliest}}{{stamp .Earliest}} {{.Text "至" "to"}} {{stamp .Latest}}{{else}}{{.Text "暂无留存记录" "None visible"}}{{end}}</p>
{{with .Comparison}}<p>{{$.Text "本期与对照期时长（小时）" "Hours in this and the previous period"}}　{{hours .DurationSeconds}} / {{hours .PreviousDurationSeconds}}</p>
<p>{{$.Text "对照期有交互记录的天数" "Previous days with interactions"}}　{{.PreviousDaysWithEvents}} / {{$.Window.Calendar.PreviousDays}}</p>
<p>{{$.Text "本期未见交互的日期" "Dates with no visible interactions"}}　{{dates .NoEventDates}}</p>
<p>{{$.Text "对照期未见交互的日期" "Previous dates with no visible interactions"}}　{{dates .PreviousNoEventDates}}</p>{{end}}
<ul>{{range .Notes}}<li>{{.}}</li>{{end}}</ul></section>
<section><h2>{{.Text "每日交互趋势" "Daily interactions"}}</h2><div class="scroll"><table><thead><tr><th>{{.Text "本地日期" "Local date"}}</th><th>{{.Text "交互" "Interactions"}}</th><th>{{.Text "有密文" "With evidence"}}</th><th>{{.Text "有风险等级" "Risk assessed"}}</th><th>{{.Text "高风险" "High risk"}}</th></tr></thead><tbody>
{{range .Daily}}<tr><td>{{.Date}}</td><td>{{.Events}}</td><td>{{.WithEvidence}}</td><td>{{.Assessed}}</td><td>{{.High}}</td></tr>{{end}}</tbody></table></div></section>
{{range .Sections}}{{$period:=eq .Scope "window"}}<section><h2>{{.Title}}<small>{{if $period}}{{$.Text "按时间窗" "By period"}}{{else}}{{$.Text "生成时快照" "At generation time"}}{{end}}</small></h2>
<div class="scroll"><table><thead><tr><th>{{$.Text "指标" "Metric"}}</th><th>{{if $period}}{{$.Text "本期" "Period"}}{{else}}{{$.Text "当前" "Current"}}{{end}}</th>{{if $period}}<th>{{$.Text "对照期" "Previous"}}</th>{{if $.Comparison}}<th>{{$.Text "数量差" "Count change"}}</th>{{end}}{{end}}</tr></thead>
<tbody>{{range .Rows}}<tr><td>{{.Label}}</td><td>{{$.Sample .Count .Denominator}}</td>{{if $period}}<td>{{$.Sample .Previous .PreviousBase}}</td>{{if $.Comparison}}<td>{{.CountDelta}}</td>{{end}}{{end}}</tr>{{end}}</tbody></table></div></section>{{end}}
</main></body></html>`))
