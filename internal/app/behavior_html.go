package app

import (
	"bytes"
	"fmt"
	"html/template"

	"github.com/Coff0xc/sahara/internal/study"
)

func behaviorScorePage(s *study.BehaviorScore) ([]byte, error) {
	type metric struct {
		Name, Note string
		Value      study.Count
	}
	rows := []metric{
		{"只给出一个类别", "单一判断 ÷ 已完成且真值已知", s.DecisionCoverage},
		{"单一判断的正确率", "单一判断中正确的比例", s.SelectiveAccuracy},
		{"答对占全部可评任务", "计入拒判造成的未答对", s.CorrectYield},
		{"始终选训练多数类", "与上一行使用相同的任务集，须有训练数据", s.MajorityYield},
		{"候选集合包含真值", "校准充足时计算，可包含多个类别", s.SetCoverage},
	}
	if s.Register.Axis != "actor" {
		rows = append(rows, metric{"未见类别被指认为已知", "未见类别的完整任务中给出单一判断的比例，越低越好", s.UnseenAssigned})
	}
	names := map[string]string{
		"human": "人工", "human_assisted": "人机协同", "llm_agent": "模型代理", "script": "脚本",
		"unseen": "登记类外", "unresolved": "真值未决", "unlabeled": "未给标签", "withdrawn": "已撤回",
		"actor": "执行方式", "family": "模型家族代号", "framework": "框架代号",
		"suppressed_fixture":                        "合成样例不展示抽样区间。",
		"suppressed_shared_tasks":                   "同组任务可能相关，未计算抽样区间。",
		"suppressed_dependence_unknown":             "未声明任务彼此独立，未计算抽样区间。",
		"wilson95_conditional_declared_independent": "Wilson 95% 区间以声明的独立测试单位为前提，仅对应本次拟合和统计分母。",
	}
	funcs := template.FuncMap{
		"label": func(key string) string {
			if v, ok := names[key]; ok {
				return v
			}
			return key
		},
		"percent": func(v float64) string { return fmt.Sprintf("%.1f%%", 100*v) },
	}
	tmpl, err := template.New("behavior").Funcs(funcs).Parse(behaviorScoreTemplate)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	err = tmpl.Execute(&out, struct {
		*study.BehaviorScore
		Metrics []metric
	}{s, rows})
	return out.Bytes(), err
}

const behaviorScoreTemplate = `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
<meta name="referrer" content="no-referrer"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>离线行为评测 · Sahara</title>
<style>
*{box-sizing:border-box}body{margin:0;background:#f3f5f3;color:#1b3338;font:16px/1.6 system-ui,"Microsoft YaHei",sans-serif}
main{margin:auto;max-width:1120px;padding:clamp(14px,4vw,46px)}header{border-top:5px solid #12645d;padding-top:1em}
small{letter-spacing:.08em;font-weight:650;color:#12645d}h1{font-size:clamp(23px,4vw,34px);line-height:1.35;margin:.35em 0}
h2{font-size:1.18em;margin:0 0 .6em}p{margin:.5em 0;color:#435c60}aside{background:#fff3cf;border-left:4px solid #a96905;color:#634316;padding:12px 16px;margin:1em 0}
section{background:white;border:1px solid #d9e0dc;border-radius:12px;padding:clamp(12px,3vw,26px);margin:18px 0;min-width:0}
.scroll{overflow:auto;max-width:100%}.scroll:focus-visible{outline:3px solid #12786f}
table{border-spacing:0;min-width:100%;font-variant-numeric:tabular-nums;text-align:right}
th,td{white-space:nowrap;padding:.65em .75em;border-bottom:1px solid #e1e8e5}th:first-child,td:first-child{text-align:left}
th:first-child{position:sticky;left:0;background:white}thead th,thead th:first-child{background:#edf5f1;color:#25584f;font-weight:600;font-size:.9em}
code{font-size:.92em;overflow-wrap:anywhere}b{color:#125c54}td.note{white-space:normal;min-width:13em;color:#415d62;text-align:left;font-size:.9em}
.rates thead th:last-child{text-align:left}.meta{display:flex;flex-wrap:wrap;gap:.18em 1em}.mobile{display:none}
@media screen and (max-width:850px){
.mobile{display:inline;font-size:.9em;color:#4b635f}.desktop{display:none}
.rates,.rates tbody{display:block}.rates thead{position:absolute;clip-path:inset(50%);width:1px;height:1px;overflow:hidden}
.rates tbody tr{display:grid;grid-template-columns:1fr auto;align-items:baseline;gap:0 .5em;padding:.75em 0;border-top:1px solid #d9e0dc}
.rates td,.rates th,.rates th:first-child{min-width:0;white-space:normal;padding:0;border:0;position:static}
.rates td:nth-child(3){grid-area:1/2;font-size:1.1em}.rates td:nth-child(2){text-align:left}
.rates td:nth-child(4){font-size:.9em}.rates td:last-child{grid-column:1/-1;text-align:left}
}
@media print{body{background:white;font-size:10pt}main{padding:0}section{break-inside:avoid;padding:10px}.scroll{overflow:visible}th,td{padding:.32em}.wide{font-size:8pt}}
</style></head><body><main>
<header><small>SAHARA　/　离线研究</small>
<h1>行为评测 · {{label .Register.Axis}}</h1>
<p class="meta"><span>入口 {{.Register.Entry}}</span><span>实验组 {{.Register.Arm}}</span><span>任务语言 {{.Register.Language}}</span><span>特征 {{.Register.Features}}</span></p>
<aside>{{if eq .Register.Source "fixture"}}<strong>合成样例</strong>　仅用于核对计算流程。{{else}}研究者声明已获同意，标签、来源和独立性未经程序核实。{{end}}实际效果未经独立校准验证。不得用此报告识别个人、断言模型身份或触发处置。</aside>
</header>
<section><h2>测试任务中有多少可以计分</h2>
<p>登记 <b>{{.Fit.Test.Registered}}</b> 个，完成 {{.Fit.Test.Complete}} 个，其中 <b>{{.KnownComplete}}</b> 个有已知类别真值。另有未完成 {{.Fit.Test.Incomplete}} 个，缺失 {{.Fit.Test.Missing}} 个，撤回 {{.Fit.Test.Withdrawn}} 个。各阶段共排除 {{.Register.Repeats}} 个重复尝试。</p>
{{if not .Fit.Ready}}<aside>训练或校准不足。全部完整测试任务都拒判，不能据此评价分类效果。</aside>{{end}}
<div class="scroll" tabindex="0" role="region" aria-label="结果与统计口径"><table class="rates"><thead><tr><th>指标</th><th>条数</th><th>比例</th><th>95% 区间</th><th>如何理解</th></tr></thead><tbody>
{{range .Metrics}}<tr><th scope="row">{{.Name}}</th>
<td>{{.Value.Numerator}} / {{.Value.Denominator}}</td><td><b>{{with .Value.Estimate}}{{percent .}}{{else}}—{{end}}</b></td>
<td>{{with .Value.Wilson95}}<span class="mobile">95% 区间 </span>{{percent .Lower}} – {{percent .Upper}}{{else}}<span class="desktop">—</span>{{end}}</td><td class="note">{{.Note}}</td></tr>{{end}}
</tbody></table></div><p>{{label .IntervalScope}} 分母为零的比例用横线表示。</p>
{{if .Fit.Majority}}<p>与多数类（{{label .Fit.Majority}}）逐题对照，两者都对 {{.Comparison.BothCorrect}} 个，仅本方法答对 {{.Comparison.PredictorOnly}} 个，仅多数类答对 {{.Comparison.MajorityOnly}} 个，都未答对 {{.Comparison.Neither}} 个。</p>{{end}}
</section>
<section><h2>真值、判断与拒判</h2><p>每项登记只进入一列。首列为真值，随后按最终判断分列。“多类”和“空集”均为拒判。“不足”指整组未满足最低训练和校准要求。</p>
<p class="mobile">可左右滑动查看全部类别。</p><div class="scroll" tabindex="0" role="region" aria-label="混淆矩阵与未观察项目"><table class="wide"><thead><tr><th>真值</th>{{range .Fit.Support}}<th>{{label .Label}}</th>{{end}}<th>多类</th><th>空集</th><th>不足</th><th>未完成</th><th>缺失</th><th>撤回</th><th>共计</th></tr></thead><tbody>
{{range $r:=.Counts}}<tr><th scope="row">{{label $r.Truth}}</th>{{range $.Fit.Support}}<td>{{index $r.Predicted .Label}}</td>{{end}}<td>{{.Ambiguous}}</td><td>{{.Empty}}</td><td>{{.NotReady}}</td><td>{{.Incomplete}}</td><td>{{.Missing}}</td><td>{{.Withdrawn}}</td><td><b>{{.N}}</b></td></tr>{{end}}
</tbody></table></div></section>
<section><h2>训练与独立校准</h2>
<p>各类至少需要 {{.Register.MinTrain}} 个训练任务及 {{.Register.MinCalibration}} 个校准任务。只有按类校准的值严格高于 {{.Fit.ThresholdPercent}}% 才进入候选集合。这个阈值不是判断正确的概率。</p>
<div class="scroll" tabindex="0" role="region" aria-label="各类样本"><table><thead><tr><th>类别</th><th>训练完成</th><th>校准完成</th><th>达到下限</th></tr></thead><tbody>
{{range .Fit.Support}}<tr><th scope="row">{{label .Label}}</th><td>{{.Training}}</td><td>{{.Calibration}}</td><td>{{if .Ready}}是{{else}}否{{end}}</td></tr>{{end}}
</tbody></table></div>
<p>训练记录完成 {{.Fit.Training.Complete}} / {{.Fit.Training.Registered}}，校准记录完成 {{.Fit.Calibration.Complete}} / {{.Fit.Calibration.Registered}}。同一任务组有多个单位的组数为 {{.Register.Shared}}。</p>
</section>
<section><h2>离线复核</h2><p>算法 <code>{{.Register.Algorithm}}</code></p>
<p>登记 <code>{{.Register.PlanSHA256}}</code></p><p>判断 <code>{{.PredictionsSHA256}}</code></p><p>真值 <code>{{.TruthSHA256}}</code> {{if .TruthCommitmentMatched}}与提供的独立封存摘要一致{{else}}合成样例未提交独立封存摘要{{end}}</p>
<p>摘要用于比对独立保存的材料。小样本和摘要仍可能关联到研究对象，请在批准范围内保管报告。</p></section>
</main></body></html>`
