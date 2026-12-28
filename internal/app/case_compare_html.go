package app

import (
	"bytes"
	"html/template"

	"github.com/Coff0xc/sahara/internal/casework"
)

func (o caseCompareOptions) page(r casework.Comparison) ([]byte, error) {
	t, err := template.New("compare").Funcs(template.FuncMap{
		"t": o.choose, "say": o.labelCase, "explain": o.explain,
	}).Parse(caseComparisonPage)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	err = t.Execute(&buf, r)
	return buf.Bytes(), err
}

const caseComparisonPage = `<!doctype html>
<html lang="{{t "zh-CN" "en"}}"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="referrer" content="no-referrer">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
<title>Sahara · {{t "案件导出对照" "Case comparison"}}</title>
<style>
*{box-sizing:border-box}body{margin:0;background:#f2f5f7;color:#1f3445;font:15px/1.55 system-ui,sans-serif;font-variant-numeric:tabular-nums}
main{max-width:1080px;padding:30px 22px;margin:auto}header{padding:28px 30px;color:white;background:#123044;border-radius:15px}
header div{display:flex;flex-wrap:wrap;gap:10px 16px;justify-content:space-between;align-items:center}
header strong{letter-spacing:.17em;color:#a4dbe1;font-size:13px}header span{font-size:13px;color:#aff6de}
header h1{font-size:27px;line-height:1.25;margin:20px 0 10px}h2{font-size:19px;margin:0 0 8px}
header p{color:#e0ebf3}p{margin:6px 0}section,article,aside{background:#fff;border:1px solid #d7e0e6;border-radius:12px;padding:20px 24px;margin-top:16px;min-width:0}
aside{background:#fff9ed;border-color:#ead7b4;color:#714310}aside h2{color:#743c16}
.grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:14px}
article h2{color:#144d63}dl{margin:10px 0 0;display:grid;grid-template-columns:auto 1fr;gap:6px 12px}
dt,p,footer,small{color:#49616f;font-size:14px}dd{font-weight:600;text-align:right;margin:0;overflow-wrap:anywhere}
.bands{max-width:100%;overflow:auto;border:1px solid #d5e1e6;margin-top:14px;border-radius:8px}
table{border-collapse:collapse;width:100%;text-align:left;font-size:14px;min-width:540px}
thead{background:#f0f6f7;color:#254959}th,td{padding:10px 13px;border-bottom:1px solid #e3ebef;vertical-align:top}th{font-weight:600}tbody tr:last-child>*{border-bottom:0}
.amount tr>*:not(:first-child){text-align:right}.amount tr>*:nth-child(n+5){background:#f7f8fd;color:#3f4d80}
.list{width:100%;margin:12px 0 0;padding:0;list-style:none}.list li{display:flex;gap:5px 12px;align-items:baseline;flex-wrap:wrap;border-top:1px solid #e1e9ee;padding:9px 0}
b,li strong{color:#154e61}li strong{min-width:40px}mark{background:#edf3ff;color:#2e4982;border-radius:5px;padding:2px 6px}
.changes{min-width:600px}.changes tr>*:first-child{min-width:80px}.changes tr>*:nth-child(2),.changes tr>*:nth-child(3){min-width:145px}
.changes span{display:block}footer{padding:18px 6px 12px}footer p{font-size:13px}p,small,aside,footer{overflow-wrap:anywhere}
@media(max-width:680px){main{padding:12px}header{padding:20px 17px}header h1{font-size:22px}section,article,aside{padding:16px}.grid{grid-template-columns:1fr;gap:0}h2{font-size:18px}dl{gap:5px 8px}}
@media print{main{padding:0}body,header,section,aside{background:white;color:black}header{padding:5px}header p,header span,header strong{color:black}section{padding:8px}.bands{overflow:visible}table,.changes{min-width:0;font-size:11px}.changes tr>*,th,td{min-width:0!important;padding:4px;overflow-wrap:anywhere}tr,li,article{break-inside:avoid}}
</style></head><body><main>
<header><div><strong>SAHARA · {{t "案件导出对照" "CASE COMPARISON"}}</strong><span>{{t "两份均经同一公钥验签" "Both verified with one public key"}}</span></div>
<h1>{{say .Relation}}</h1><p>{{explain .Relation}}</p></header>
{{if not .Comparable}}<aside><h2>{{t "需要核对" "Review needed"}}</h2>{{say .Reason}}</aside>
{{else}}{{with .Details}}
<div class="grid">
<article><h2>{{t "左份" "Left"}} · R{{.Left.Revision}}</h2>{{template "side" .Left}}</article>
<article><h2>{{t "右份" "Right"}} · R{{.Right.Revision}}</h2>{{template "side" .Right}}</article>
</div>
<aside>{{t "仅一份收录的事实不能证明另一份已删除记录。签名只绑定本次导出的内容，不保证原始证据完整或当前仍可读取。左右顺序由审阅人指定。" "One-sided coverage does not prove deletion. Signatures bind the exported content only. Original evidence can be incomplete or no longer accessible. The reviewer sets the left and right order."}}</aside>
<section id="evidence"><h2>{{t "证据覆盖" "Evidence coverage"}}</h2>
<p>{{t "按相同引用配对。主事实和人工关联事实分开计算。同一事件可以改变分组。核对检查点时还要匹配其两项签名绑定。" "Matching uses the same references. Primary and reviewed facts are counted separately. Events can move between groups. A common checkpoint requires both signed bindings to match."}}</p>
{{template "sets" .Sets}}</section>
<section id="gaps"><h2>{{t "留存和证据缺口" "Retention and evidence gaps"}}</h2>
{{if .Gaps}}<p>{{t "同类缺口也可能指向不同事件或会话。缺口不再列出，可能只是对应事实已经离开导出范围。" "Gaps of one type may refer to different events or sessions. A gap can disappear when the underlying fact falls out of scope."}}</p>
{{template "sets" .Gaps}}
{{else}}<p>{{t "两份均未列明缺口。仍需核对授权范围及留存策略。" "Neither export lists gaps. Confirm authorization scope and retention separately."}}</p>{{end}}</section>
<section id="reviews"><h2>{{t "右份追加的复核" "Additional reviews on the right"}} · {{len .Reviews}}</h2>
{{if .Reviews}}<p>{{t "撤回只针对原关联。蜜标撤销表示签名历史中存在该记录，离线工具未执行任何处置。" "A withdrawal affects its original association. Any decoy revocation shown here is a signed historical record. This offline tool takes no action."}}</p>
<ul class="list">{{range .Reviews}}<li><strong>R{{.Revision}}</strong><b>E{{.Event}}</b>{{say .Action}}{{if .WithdrawnRevision}}<mark>{{t "原关联" "Original"}} R{{.WithdrawnRevision}}</mark>{{end}}</li>{{end}}</ul>
{{else}}<p>{{t "未见追加复核记录。" "No additional review records."}}</p>{{end}}</section>
{{if .Handoffs}}<section id="edges"><h2>{{t "单侧交接记录" "One-sided handoff records"}}</h2><ul class="list">
{{range .Handoffs}}<li><strong>{{say .Side}}</strong><b>E{{.From}} → E{{.To}}</b></li>{{end}}</ul></section>{{end}}
<section id="changes"><h2>{{t "事实差异和复核引用" "Fact differences and review references"}}</h2>
{{if .Events}}<p>{{t "E 编号仅用于这份报告。序号从 1 起，指向各自包内对应事实列表的位置。只列出变化类型，不展示原始字段值。窄屏可横向滚动。" "E numbers apply only to this report. Positions start at 1 in the relevant list in each export. Only change categories are shown. Scroll horizontally on small screens."}}</p>
<div class="bands" tabindex="0" role="region" aria-label="{{t "事实明细" "Fact details"}}"><table class="changes"><thead><tr>
<th>{{t "本地编号" "Local ref"}}</th><th>{{t "左份位置" "Left position"}}</th><th>{{t "右份位置" "Right position"}}</th><th>{{t "对照结果" "Observation"}}</th></tr></thead>
<tbody>{{range .Events}}<tr><th scope="row">E{{.Event}} {{if .Anchor}}<span>{{t "锚点" "Anchor"}}</span>{{end}}</th>
<td>{{say .Left}}{{if .LeftIndex}} #{{.LeftIndex}}{{end}}</td><td>{{say .Right}}{{if .RightIndex}} #{{.RightIndex}}{{end}}</td>
<td>{{range .Fields}}<span>{{say .}}</span>{{else}}{{t "引用，未见字段差异" "Reference with no field difference"}}{{end}}</td></tr>{{end}}</tbody></table></div>
{{else}}<p>{{t "未发现逐项变化或新增引用。仍请检查上方缺口。" "No individual changes or new references. Check the gaps above."}}</p>{{end}}</section>
{{end}}{{end}}
<footer><p>{{t "本地复算结果 · 请限制传阅。报告本身未签名。需要复核时，应使用保管的两份原始导出和经独立渠道确认的站点公钥重新计算。" "Offline result · Restrict distribution. The report itself is unsigned. Recompute from the original exports and a site public key confirmed through a trusted independent channel."}}</p></footer>
</main></body></html>
{{define "side"}}<dl><dt>{{t "导出格式" "Format"}}</dt><dd>{{.BundleFormat}}</dd><dt>{{t "锚点事实" "Anchor fact"}}</dt><dd>{{if .AnchorPresent}}{{t "已收录" "Included"}}{{else}}{{t "缺失" "Missing"}}{{end}}</dd>
<dt>{{t "证据缺口" "Gaps"}}</dt><dd>{{.GapCount}}</dd><dt>{{t "影子规则" "Shadow rule"}}</dt><dd>{{say .RuleResult}}</dd></dl>{{end}}
{{define "sets"}}<div class="bands" tabindex="0" role="region" aria-label="{{t "覆盖数量" "Coverage counts"}}"><table class="amount"><thead><tr>
<th>{{t "类别" "Category"}}</th><th>{{t "左份" "Left"}}</th><th>{{t "右份" "Right"}}</th><th>{{t "共有" "Both"}}</th><th>{{say "left"}}</th><th>{{say "right"}}</th></tr></thead><tbody>
{{range .}}<tr><th scope="row">{{say .Category}}</th><td>{{.Left}}</td><td>{{.Right}}</td><td>{{.Both}}</td><td>{{.LeftOnly}}</td><td>{{.RightOnly}}</td></tr>{{end}}</tbody></table></div>{{end}}`
