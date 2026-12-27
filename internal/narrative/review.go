package narrative

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/scenario"
)

const ReviewPage = "/status/reviews"
const ReviewJSON = "/api/v2/reviews/status"

// Fixed first-party styles. No JavaScript, forms, fonts or remote assets.
const reviewCSS = `
*{box-sizing:border-box}
body{font:16px/1.55 system-ui,sans-serif;background:#f2f5f5;color:#19373c;margin:0}
main{max-width:760px;padding:clamp(16px,5vw,40px);margin:3vh auto}
header,footer,.meta{display:flex;gap:12px;align-items:center;justify-content:space-between;flex-wrap:wrap}
header{padding:12px 0 24px;border-bottom:1px solid #ccd7d9}
a{color:#115f68;text-underline-offset:4px}
strong{font-size:1.1em}
h1{font-size:clamp(26px,5vw,36px);line-height:1.25;margin:30px 0 16px}
h2{font-size:18px;margin:28px 0 8px}
section{background:white;border:1px solid #d8e1e3;box-shadow:0 2px 8px #1b444308;border-radius:12px;padding:22px}
section strong{font-size:24px}
time,small,footer{font-size:13px;font-variant-numeric:tabular-nums;color:#4c6569}
section .meta{margin-top:12px}
ol{list-style:none;padding:0;margin:0}
li{border-bottom:1px solid #d9e1e2;padding:14px 0;display:grid;grid-template-columns:1fr 1fr auto;align-items:center;gap:10px}
li strong{font-size:15px}
footer{margin-top:22px}
@media(max-width:580px){li{grid-template-columns:1fr 1fr}li time{grid-column:1/-1}main{margin:0 auto}}
`

func ReviewCSP() string {
	digest := sha256.Sum256([]byte(reviewCSS))
	return "default-src 'none'; style-src 'sha256-" + base64.StdEncoding.EncodeToString(digest[:]) + "'; form-action 'none'; frame-ancestors 'none'; base-uri 'none'"
}

// All content is selected from fixed translations or formatted from validated
// numeric values and UTC timestamps. No operator or visitor text is rendered.
func ReviewHTML(s scenario.ReviewStatus) string {
	if !s.Valid() {
		return ""
	}
	text := func(zh, en string) string {
		if s.Language == "zh-CN" {
			return zh
		}
		return en
	}
	title := text("构建制品复核", "Build artifact review")
	if s.Template == "data-catalog" {
		title = text("数据目录复核", "Data catalog review")
	} else if s.Template == job.DeviceHandoff {
		title = text("设备检修交接", "Equipment inspection handoff")
	}
	labels := map[string]string{
		"pending": text("待发布", "Pending"), "approved": text("已批准", "Approved"), "held": text("暂缓", "On hold"),
		"withdrawn": text("已撤回", "Withdrawn"), "reapproved": text("再次批准", "Reapproved"), "expired": text("当日到期", "Expired"),
		"inspection_due": text("待检修", "Awaiting inspection"), "inspection_ready": text("检修报告就绪", "Inspection report ready"),
		"inspection_missing": text("缺少检修报告", "Inspection report missing"), "handoff_open": text("可交接复核", "Open for review"),
		"handoff_blocked": text("交接暂缓", "Handoff on hold"), "recheck_due": text("等待复检", "Recheck due"),
		"recheck_blocked": text("复检未通过", "Recheck blocked"), "handoff_ready": text("复检后可复核", "Ready after recheck"),
		"handoff_closed": text("复核窗口已关闭", "Review window closed"), "handoff_overdue": text("交接逾期", "Handoff overdue"),
	}
	details := func(v scenario.ReviewRevision) string {
		if v.Revision == 0 {
			return text("尚无业务修订", "No revision yet")
		}
		if s.Template == job.DeviceHandoff {
			return fmt.Sprintf(text("检修单 %d · 修订 %d", "Work order %d · Revision %d"), v.Edition, v.Revision)
		}
		return fmt.Sprintf(text("第 %d 版 · 修订 %d", "Edition %d · Revision %d"), v.Edition, v.Revision)
	}
	stamp := func(t time.Time) string {
		return `<time datetime="` + t.UTC().Format(time.RFC3339) + `">` + t.UTC().Format("2006-01-02 15:04 UTC") + `</time>`
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<!doctype html><html lang="%s"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>%s</title><style>%s</style></head><body><main>`, s.Language, title, reviewCSS)
	fmt.Fprintf(&b, `<header><strong>%s</strong><a href="%s">%s</a></header><h1>%s</h1><section><strong>%s</strong><div class="meta"><span>%s</span>`, text("业务状态", "Service status"), ReviewPage, text("刷新状态", "Refresh"), title, labels[s.Current.Status], details(s.Current))
	if s.Current.Effective != nil {
		b.WriteString(stamp(*s.Current.Effective))
	}
	fmt.Fprintf(&b, `</div></section><h2>%s</h2>`, text("此前变更", "Previous changes"))
	if len(s.Previous) == 0 {
		b.WriteString("<small>" + text("暂无更早的变更", "No previous changes") + "</small>")
	} else {
		b.WriteString("<ol>")
		for _, r := range s.Previous {
			fmt.Fprintf(&b, `<li><strong>%s</strong><small>%s</small>%s</li>`, labels[r.Status], details(r), stamp(*r.Effective))
		}
		b.WriteString("</ol>")
	}
	fmt.Fprintf(&b, `<footer><span>%s · %s</span><a href="%s">%s</a></footer></main></body></html>`, text("读取时间", "Observed"), stamp(s.Observed), ReviewJSON, text("查看 JSON", "View JSON"))
	return b.String()
}
