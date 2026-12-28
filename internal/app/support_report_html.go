package app

import (
	"bytes"
	"fmt"
	"html/template"
	"strings"
)

func (r supportReport) brief() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Sahara 本机排障 · %s\n检查工具 %s · 运行中程序版本 %s\n%s · %s",
		r.Checked.Format("2006-01-02 15:04 UTC"), r.ToolVersion, r.runtimeLabel(), supportModes[r.Mode], supportLabels[r.Status])
	for i, c := range r.Checks {
		if supportRank[c.Status] > 0 {
			fmt.Fprintf(&b, "\n%s  %s", supportCatalog[i].name, c.Reason)
		}
	}
	return b.String()
}

func (r supportReport) html() ([]byte, error) {
	t, err := template.New("support").Funcs(template.FuncMap{
		"label":   func(key string) string { return supportLabels[key] },
		"title":   func(i int) string { return supportCatalog[i].name },
		"message": func(c supportCheck) string { return supportText[c.Reason].text },
		"mode":    func() string { return supportModes[r.Mode] },
		"runtime": r.runtimeLabel, "brief": r.brief,
		"limits": func() string { return supportLimits },
	}).Parse(supportHTML)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, r); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Static and self-contained, even the shareable summary uses native
// selection. The report never opens an address or copies to a clipboard.
const supportHTML = `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; form-action 'none'; base-uri 'none'">
<meta name="referrer" content="no-referrer"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Sahara · 本机排障报告</title>
<style>
*{box-sizing:border-box}body{margin:0;background:#f2f5f4;font:15px/1.6 system-ui,"Microsoft YaHei",sans-serif;color:#152f32;font-variant-numeric:tabular-nums}
main{margin:auto;max-width:1140px;padding:36px 32px 56px}p,h1,h2,dl,dd,ol,pre{margin:0}
header,.brand,.headline{display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap}
header{padding-bottom:22px;border-bottom:1px solid #c3cecd;color:#435c60;font-size:14px}
.brand{letter-spacing:.16em;color:#105c54;font-weight:800}.brand i{width:30px;height:24px;background:currentColor;clip-path:polygon(0 100%,35% 8%,51% 48%,69% 0,100% 100%)}
.headline{margin:26px 0 18px}h1{font-size:30px;line-height:1.4}h2{font-size:18px;margin-bottom:12px}
.stats{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));background:#153f41;color:white;padding:21px 26px;border-radius:12px;gap:16px}
.stats dt{font-size:13px;color:#c2dcdb}.stats dd{font-size:20px;font-weight:650;overflow-wrap:anywhere}.stats div+div{border-left:1px solid #527072;padding-left:24px}
.pill{display:inline-block;flex:none;font-weight:650;color:var(--fg);background:var(--bg);border-radius:6px;padding:3px 10px;font-size:13px;white-space:nowrap}
.headline .pill{font-size:15px;padding:4px 15px}.ok{--bg:#e2f3e9;--fg:#155b41}.warning{--bg:#fff0cf;--fg:#814b0b}.critical{--bg:#fce3df;--fg:#992d26}
.unknown{--bg:#e7edf8;--fg:#345182}.skipped,.disabled{--bg:#eef1f2;--fg:#546367}
.columns{display:grid;grid-template-columns: minmax(0,1.85fr) minmax(300px,1fr);gap:20px;margin-top:20px;align-items:start}
section{background:white;border:1px solid #dae2df;border-radius:12px;padding:22px 24px}aside{grid-column:2;grid-row:1;display:grid;gap:16px;min-width:0}
.detail{grid-column:1;grid-row:1}.row{display:grid;grid-template-columns: minmax(130px,1fr) 70px minmax(0,1.75fr);gap:12px;align-items:center;border-top:1px solid #e9eeec;padding:12px 0;break-inside:avoid}
.row dt{font-weight:600}.row dd:last-child,aside p,footer{font-size:14px;color:#466064}.row:last-child{padding-bottom:0}ol{padding-left:1.4em}li+li{margin-top:10px}li::marker{color:#126259;font-weight:700}
pre{font:13px/1.75 ui-monospace,Consolas,monospace;color:#174b4b;white-space:pre-wrap;overflow-wrap:anywhere;background:#edf5f2;padding:13px;border-radius:7px;user-select:all;margin-bottom:12px}
aside p+p{margin-top:9px}footer{margin-top:24px;border-top:1px solid #c3cecd;padding-top:15px}
@media(max-width:920px){.columns{display:flex;flex-direction:column}.columns>*{width:100%}aside{grid-template-columns:repeat(2,minmax(0,1fr))}}
@media(max-width:620px){main{padding:18px 14px 30px}header{padding-bottom:16px;font-size:12px}h1{font-size:24px}.headline{margin:19px 0 14px}.stats{display:block;padding:15px 18px}.stats>div{display:flex;align-items:baseline;justify-content:space-between;gap:8px}.stats div+div{border:none;border-top:1px solid #527072;padding:8px 0 0;margin-top:8px}.stats dd{font-size:16px}.columns,aside{gap:12px}aside{grid-template-columns:100%}section{padding:17px}.row{grid-template-columns:1fr auto;gap:4px 10px}.row dd:last-child{grid-column:1/-1}}
@media print{body{background:white;font-size:12px}main{max-width:none;padding:0}.columns{display:block}.stats, .stats dt{background:white;color:#153f41}.stats{border:1px solid #839f9a;padding:8px}.row{padding:5px 0}section{margin-bottom:12px}aside{display:block}.pill{border:1px solid currentColor}aside section{break-inside:avoid}}
</style></head><body><main>
<header><span class="brand"><i aria-hidden="true"></i>SAHARA</span><time>{{.Checked.Format "2006-01-02 15:04 UTC"}}</time></header>
<div class="headline"><h1>本机排障报告</h1><span class="pill {{.Status}}">{{label .Status}}</span></div>
<dl class="stats"><div><dt>检查模式</dt><dd>{{mode}}</dd></div><div><dt>检查工具版本</dt><dd>{{.ToolVersion}}</dd></div><div><dt>运行中程序版本</dt><dd>{{runtime}}</dd></div></dl>
<div class="columns"><aside>
<section><h2>下一步</h2>{{if .Advice}}<ol>{{range .Advice}}<li>{{.}}</li>{{end}}</ol>{{else}}<p>已检查的项目没有需要处理的异常。</p>{{end}}
<p>{{if eq .Mode "online"}}本次仅核对本机服务状态和运行条件。需要检查数据库时，请正常停止站点后重新生成。{{else if eq .Mode "offline"}}本次没有启动服务。实际运行状态需要启动后另行查看。{{else}}本次未确认站点已停机，不要直接切换或升级。{{end}}</p>
</section>
<section><h2>给维护者的摘要</h2><pre tabindex="0">{{brief}}</pre><p>选中上面的摘要即可手动复制。{{.Sharing}}</p></section>
</aside>
<section class="detail"><h2>检查明细</h2><dl>{{range $i,$row:=.Checks}}<div class="row"><dt>{{title $i}}</dt><dd><span class="pill {{.Status}}">{{label .Status}}</span></dd><dd>{{message .}}</dd></div>{{end}}</dl></section>
</div>
<footer>{{limits}} 中心检查点回执只反映一次中心试恢复记录，不覆盖整站备份。此页不会自动刷新或发送报告。</footer>
</main></body></html>`
