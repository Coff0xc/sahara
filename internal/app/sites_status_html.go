package app

import (
	"bytes"
	"fmt"
	"html/template"
	"time"
)

func (r sitesReport) html() ([]byte, error) {
	t, err := template.New("sites").Funcs(template.FuncMap{
		"label": siteLabel, "stamp": func(n int64) string { return time.Unix(n, 0).UTC().Format("2006-01-02 15:04") },
		"instant": func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05 UTC") },
		"space": func(free *int64) string {
			if free == nil {
				return "未采到"
			}
			if *free < 1<<20 {
				return fmt.Sprintf("%d B", *free)
			}
			if *free < 1<<30 {
				return fmt.Sprintf("%.1f MiB", float64(*free)/(1<<20))
			}
			return fmt.Sprintf("%.2f GiB", float64(*free)/(1<<30))
		},
		"pending": func(depth *int64) string {
			if depth == nil {
				return "未知"
			}
			return fmt.Sprint(*depth)
		},
		"detail": func(s siteObservation) string { return s.details() },
	}).Parse(sitesHTML)
	if err != nil {
		return nil, err
	}
	var data bytes.Buffer
	if err := t.Execute(&data, r); err != nil {
		return nil, err
	}
	return data.Bytes(), nil
}

// No external resources, scripts, links or live network requests.
const sitesHTML = `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
<meta name="referrer" content="no-referrer"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Sahara · 多中心运行快照</title>
<style>
*{box-sizing:border-box}body{margin:0;background:#f3f6f6;color:#182f36;font:15px/1.6 system-ui,"Microsoft YaHei",sans-serif;font-variant-numeric:tabular-nums}
main{max-width:1120px;margin:auto;padding:40px 24px 56px}header,.head,.counts,.pair{display:flex;justify-content:space-between;align-items:center;gap:12px;flex-wrap:wrap}
header{border-bottom:1px solid #c3d3d6;padding-bottom:18px}h1,h2,p{margin:0}h1{font-size:28px;letter-spacing:.02em}h2{font-size:20px;overflow-wrap:anywhere}
small,footer,time,dt{color:#455f69;font-size:13px}strong{letter-spacing:.14em;color:#106355}header time{font:14px ui-monospace,monospace}
.counts{display:grid;grid-template-columns:repeat(4,1fr);gap:12px;margin:24px 0}.counts div{border-bottom:3px solid currentColor;padding:8px 14px;background:white;display:flex;align-items:center;justify-content:space-between}
.counts b{font-size:29px}.ok{color:#08634c}.warning{color:#875300}.critical{color:#a92c3e}.unknown{color:#505f73}
section{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(400px,100%),1fr));gap:16px}article{background:#fff;border:1px solid #dce5e6;border-radius:14px;padding:20px;break-inside:avoid}
article p{padding:12px 0;font-size:14px}article .head span{border:1px solid currentColor;padding:1px 10px;border-radius:16px;font-weight:650;font-size:13px}
.pair{border-top:1px solid #e9eeee;padding:7px 0}dl{margin:0}dd{font-weight:550;margin:0;overflow-wrap:anywhere}.meta{margin-top:10px;display:block}footer{margin-top:25px;border-top:1px solid #c3d3d6;padding-top:16px}
@media(max-width:610px){main{padding:22px 15px}h1{font-size:23px}.counts{grid-template-columns:repeat(2,1fr);gap:8px}article{padding:16px}.pair{gap:2px 8px}}
@media print{body{background:white}main{padding:0}section{display:block}article{margin-bottom:12px}}
</style></head><body><main>
<header><div><strong>SAHARA</strong><h1>多中心运行快照</h1></div><time>{{instant .Generated}}</time></header>
<div class="counts"><div class="ok">正常<b>{{.OK}}</b></div><div class="warning">关注<b>{{.Warning}}</b></div><div class="critical">严重<b>{{.Critical}}</b></div><div class="unknown">未核验<b>{{.Unknown}}</b></div></div>
<section>{{range .Sites}}<article>
<div class="head"><h2>{{.Alias}}</h2><span class="{{.Status}}">{{label .Status}}</span></div>
<p class="{{.Status}}">{{detail .}}</p>
{{with .Snapshot}}<dl>
<div class="pair"><dt>存储</dt><dd>{{if .Ready}}就绪{{else}}未就绪{{end}}</dd></div>
<div class="pair"><dt>主库 / 可用空间</dt><dd>{{if .Readable}}可读{{else}}读取失败{{end}} / {{space .PrimaryFree}}</dd></div>
{{if .Replica}}<div class="pair"><dt>副本 / 可用空间</dt><dd>{{if .ReplicaReady}}就绪{{else}}未就绪{{end}} / {{space .ReplicaFree}}</dd></div>{{end}}
<div class="pair"><dt>最低可用空间</dt><dd>{{space .Minimum}}</dd></div>
{{with .Readings}}
<div class="pair"><dt>普通事件用量 / 上限</dt><dd>{{.Ordinary.Used}} / {{.Ordinary.Limit}}</dd></div>
<div class="pair"><dt>SSH 生命周期用量 / 上限</dt><dd>{{.SSH.Used}} / {{.SSH.Limit}}</dd></div>
<div class="pair"><dt>Agent 事件用量 / 上限</dt><dd>{{.Agent.Used}} / {{.Agent.Limit}}</dd></div>
<div class="pair"><dt>离线 / 暂停节点</dt><dd>{{.Offline}} / {{.Paused}}</dd></div>
<div class="pair"><dt>队列上报（新鲜 / 过期 / 未报）</dt><dd>{{.Fresh}} / {{.Stale}} / {{.Unknown}}</dd></div>
<div class="pair"><dt>已满通道（仅新鲜样本）</dt><dd>{{if .Fresh}}{{.Full}}{{else}}未知{{end}}</dd></div>
<div class="pair"><dt>待送达（仅新鲜样本）</dt><dd>{{pending .Pending}}</dd></div>
<div class="pair"><dt>通知死信 / 撤回失败</dt><dd>{{.Dead}} / {{.Failed}}</dd></div>
{{else}}<div class="pair"><dt>运行读数</dt><dd>未采到</dd></div>{{end}}
<div class="pair"><dt>上次试恢复（UTC）</dt><dd>{{if .Verified}}{{stamp .Verified}}{{else}}未确认{{end}}</dd></div>
<div class="pair"><dt>服务证书到期（UTC）</dt><dd>{{stamp .TLSExpiry}}</dd></div>
</dl>{{else}}<small>无法核验，未计入任何运行读数。</small>{{end}}
<small class="meta">用时 {{.ElapsedMS}} ms{{with .Snapshot}} · 采样 {{stamp .Checked}} UTC{{end}}</small></article>{{end}}</section>
<footer>本地只读报告，按配置顺序列出 {{len .Sites}} 个中心。各站独立采样，页面不会自动刷新。存储就绪与事件接纳能力分别判断，缺失的队列样本不计为零。</footer>
</main></body></html>`
