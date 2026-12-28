package app

import (
	"bytes"
	"fmt"
	"html/template"
	"time"

	"github.com/Coff0xc/sahara/internal/quarantine"
)

func quarantineReportHTML(q quarantine.Request, report quarantine.Report) ([]byte, error) {
	label := map[string]string{
		"verify": "全库核验", "list": "样本清单", "show": "复核历史", "all": "全部记录",
		"retained": "仍在库", "pending": "待复核", "held": "留置中", "eligible": "允许清理", "due": "已到期", "expired": "副本已清理",
		"benign": "人工标记正常", "suspicious": "人工标记可疑", "inconclusive": "尚无定论",
		"import": "导入副本", "review": "人工复核", "hold": "开始留置", "unhold": "解除留置", "expire": "到期清理",
	}
	fn := template.FuncMap{
		"label": func(v string) string { return label[v] },
		"stamp": func(v time.Time) string { return v.UTC().Format("2006-01-02 15:04:05") },
		"size": func(n int64) string {
			if n < 1024 {
				return fmt.Sprintf("%d B", n)
			}
			if n < 1<<20 {
				return fmt.Sprintf("%.1f KiB", float64(n)/1024)
			}
			return fmt.Sprintf("%.2f MiB", float64(n)/(1<<20))
		},
	}
	tpl, err := template.New("quarantine").Funcs(fn).Parse(quarantineHTML)
	if err != nil {
		return nil, err
	}
	view := struct {
		quarantine.Report
		Filter     string
		Additional bool
		Offset     int
	}{report, q.Filter, q.EventID != "" || q.SHA256 != "", q.Offset}
	var out bytes.Buffer
	err = tpl.Execute(&out, view)
	return out.Bytes(), err
}

const quarantineHTML = `<!doctype html>
<html lang="zh-CN"><head>
<meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Sahara · 样本检疫{{label .Action}}</title>
<style>
*{box-sizing:border-box}body{margin:0;background:#f0f4f6;color:#142d3d;font:15px/1.6 system-ui,"Microsoft Yahei",sans-serif;font-variant-numeric:tabular-nums}
main,header>div{width:min(100% - 36px,960px);margin:auto}
header{background:#112f41;color:#fff;padding:27px 0 30px;border-bottom:4px solid #80d9c3}
header p,.tag{margin:0;color:#b4e8df;letter-spacing:.06em;font-weight:600;font-size:13px}
header p:last-child{color:#d6e5ee;letter-spacing:0;font-weight:400}
h1{font-size:clamp(23px,4.5vw,32px);margin:8px 0}h2{font-size:18px;margin:0 0 12px}p{margin:.5em 0}
main{padding:20px 0 36px}section,.metric{background:white;border:1px solid #d6e2e8;border-radius:12px;padding:20px;margin-top:14px}
.metrics{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:12px}
.metric{margin:0;font-size:14px;color:#3b5667;padding:14px 18px}
.metric strong{display:block;font-size:30px;line-height:1.45;color:#16394c}
.metric.warm strong,.warm{color:#92510f}
.grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:14px}
progress{width:100%;height:14px;accent-color:#0d7365}
.row{display:flex;gap:12px;justify-content:space-between;border-top:1px solid #e2e9ed;padding:9px 0;flex-wrap:wrap}
small,.muted,footer{color:#485e6d;font-size:13px}code{font-size:13px;overflow-wrap:anywhere;color:#1d455c}b{font-weight:650}
article{border-top:1px solid #d6e2e8;padding:13px 0;break-inside:avoid}
article p{margin:5px 0 0}em{display:inline-block;font:600 13px system-ui;border-radius:4px;padding:3px 8px;color:#225869;background:#e7f1f6;margin-right:5px}
em.warn{color:#804513;background:#fff0d9}footer{border-top:1px solid #c3d4de;padding-top:14px;margin-top:20px}
@media(max-width:670px){.grid{display:block}.metrics{grid-template-columns:repeat(2,minmax(0,1fr));gap:9px}section,.metric{padding:14px}}
@media print{body{background:white;font-size:12px}header{background:white;color:#0a2a38;padding:10px 0}header p,header p:last-child{color:#24485a}.row,.metric,footer,h2{break-inside:avoid}h2{break-after:avoid}section{border:0;padding:6px 0}.metrics,.grid{gap:10px}main,header>div{width:100%}}
</style></head>
<body><header><div><p>SAHARA　/　离线保管</p><h1>样本检疫 · {{label .Action}}</h1>
<p>核验于 {{stamp .CheckedAt}} UTC　{{.BodiesVerified}} 份在库副本内容核对通过</p></div></header>
<main><div class="metrics">
<div class="metric">在库副本<strong>{{.Retained}}</strong></div>
<div class="metric{{if .Pending}} warm{{end}}">待复核<strong>{{.Pending}}</strong></div>
<div class="metric">留置中<strong>{{.Held}}</strong></div>
<div class="metric">可清理<strong>{{.Eligible}}</strong></div></div>
<div class="grid"><section><h2>复核进度</h2>
<div class="row">人工标记正常<b>{{.Benign}}</b></div>
<div class="row">人工标记可疑<b>{{.Suspicious}}</b></div>
<div class="row">尚无定论<b>{{.Inconclusive}}</b></div>
{{if .OldestPending}}<p class="warm">最早待复核的副本于 {{stamp .OldestPending}} UTC 入库。</p>{{end}}
<p class="muted">人工结论只统计在库记录。待复核及留置可能重叠。</p></section>
<section><h2>容量与保留</h2>
<b>{{size .RetainedBytes}} / {{size .Capacity}}</b> <small>按原始字节计</small>
<progress aria-label="已使用的原始字节额度" value="{{.RetainedBytes}}" max="{{.Capacity}}"></progress>
<p>保留 {{.Retention}} 天。{{.Due}} 份到期，其中 {{.Blocked}} 份仍受保护。累计清理 {{.Expired}} 份。</p>
{{if .NextDue}}<p>下次到期　{{stamp .NextDue}} UTC</p>{{end}}
<p class="muted">剩余样本名额 {{.RemainingSlots}}，未预留的操作次数 {{.FreeChanges}}。磁盘实际用量另计。</p></section></div>
{{if eq .Action "list"}}<section id="selection"><h2>{{label .Filter}} · 本页 {{len .Items}} / 匹配 {{.Matches}}</h2>
<p class="muted">判定时点 {{stamp .AsOf}} UTC，跳过 {{.Offset}} 条。{{if .Additional}}另有限定的事件或文件条件。{{end}}上方数字为全库统计。</p>
{{range .Items}}{{template "item" .}}{{else}}<p>当前条件下没有可显示的记录。</p>{{end}}
{{if .NextOffset}}<p>还有后续记录。保持相同查询条件、版本和判定时点，从偏移量 {{.NextOffset}} 继续。</p>{{end}}</section>{{end}}
{{if .Sample}}<section id="review"><h2>单份记录</h2>{{template "item" .Sample}}
{{range .History}}<div class="row"><b>#{{.Sequence}}　{{label .Operation}} {{label .Review}}</b><span>{{stamp .At}} UTC</span></div>{{end}}</section>{{end}}
<section><h2>处理提示</h2>
{{if .Pending}}<p>优先核实来源和已有的独立分析记录，再登记人工结论。仍需保留的副本应单独留置。</p>{{end}}
{{if .Blocked}}<p>已到期且受保护的副本不能清理。留置需要人工解除，未复核的记录需要先复核。</p>{{end}}
{{if .Eligible}}<p>清理前需再查最新记录，核准样本编号、文件摘要和留存要求。这里不会自动删除。</p>{{end}}
<p>这份报告只反映核验时的本机账本。文件内容未运行，事件关系由提交人填写，人工结论未经独立验证。</p></section>
<footer>私有资料 · 第 {{.LedgerEntries}} 条记录后的账本摘要<br><code>{{.Head}}</code>
<p>离线页面没有签名。请另存可信的账本摘要，回到原程序复核。禁止将本报告直接当作对外威胁通告。</p></footer></main></body></html>
{{define "item"}}<article><code>{{.ID}}</code>
<p><em>{{label .Review}}</em>{{if .Expired}}<em>已清理</em>{{else if .Hold}}<em class="warn">留置中</em>{{else if .Eligible}}<em>可清理</em>{{end}} {{size .Bytes}} · 修订 {{.Revision}}</p>
<p class="muted">入库 {{stamp .Imported}} UTC　到期 {{stamp .Due}} UTC</p></article>{{end}}`
