package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

const supportUsage = "sahara support-report (--personal | --site ABS_DIR) [--json] [--html NEW.support.html]"
const supportSharing = "仅本机生成。含检查时间、检查工具版本、运行模式和分项结论，仍可能透露运维状态。发送前请核对接收人和内容。"

var (
	errSupportArgs      = errors.New("请明确选择一个已有站点。用法 " + supportUsage)
	errSupportAttention = errors.New("排障报告有待处理或未核验项，请查看建议。")
	errSupportOutput    = errors.New("无法安全输出报告。HTML 请使用站点及程序以外的已有私有目录、绝对路径和全新 .support.html 文件名。")
	errSupportCancel    = errors.New("自查已中断，请重新检查。")
)

// No source objects, arbitrary details or errors cross this boundary. All
// check names, conclusions and guidance come from supportCatalog/supportText.
type supportReport struct {
	Format         string         `json:"format"`
	Checked        time.Time      `json:"checked_at"`
	ToolVersion    string         `json:"tool_version"`
	ServiceVersion string         `json:"service_version"`
	Mode           string         `json:"mode"`
	Status         string         `json:"status"`
	Checks         []supportCheck `json:"checks"`
	Advice         []string       `json:"advice"`
	Sharing        string         `json:"sharing"`
}
type supportCheck struct {
	Key    string `json:"key"`
	Status string `json:"status"`
	Reason string `json:"reason"`
}
type supportOptions struct {
	root, html string
	asJSON     bool
}

func parseSupportOptions(args []string) (supportOptions, error) {
	var opt supportOptions
	fs := flag.NewFlagSet("support-report", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var personal bool
	boolean := func(name string, p *bool) {
		fs.BoolFunc(name, "", func(v string) error {
			if *p || v != "true" {
				return errSupportArgs
			}
			*p = true
			return nil
		})
	}
	path := func(name string, p *string) {
		fs.Func(name, "", func(v string) error {
			if *p != "" || !supportLocalName(v) {
				return errSupportArgs
			}
			*p = v
			return nil
		})
	}
	boolean("personal", &personal)
	boolean("json", &opt.asJSON)
	path("site", &opt.root)
	path("html", &opt.html)
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || personal == (opt.root != "") {
		return opt, errSupportArgs
	}
	if personal {
		dir, err := personalSitePath()
		if err != nil || !supportLocalName(dir) {
			return opt, errSupportArgs
		}
		opt.root = dir
	}
	return opt, nil
}

func (o supportOptions) destination() (backupFolder, error) {
	dir := filepath.Dir(o.html)
	if !strings.HasSuffix(o.html, ".support.html") || filepath.Base(o.html) == ".support.html" || privateDirLocation(o.html) != "" ||
		snapshotUnder(o.root, dir) || snapshotUnder(dir, o.root) {
		return backupFolder{}, errSupportOutput
	}
	target, err := planBackupFolder(dir)
	if err != nil || target.create {
		return backupFolder{}, errSupportOutput
	}
	// Capture the identity from an open directory. A Windows path stat may
	// defer its file-ID lookup until the first comparison.
	opened, err := os.Open(dir)
	if err != nil {
		return backupFolder{}, errSupportOutput
	}
	pinned, err := opened.Stat()
	if closeErr := opened.Close(); err != nil || closeErr != nil || !os.SameFile(target.info, pinned) {
		return backupFolder{}, errSupportOutput
	}
	target.info = pinned
	if _, err := os.Lstat(o.html); !errors.Is(err, os.ErrNotExist) {
		return backupFolder{}, errSupportOutput
	}
	return target, nil
}

func runSupportReport(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		if _, err := fmt.Fprintln(stdout, supportUsage+"\n"+supportSharing); err != nil {
			return errSupportOutput
		}
		return nil
	}
	opt, err := parseSupportOptions(args)
	if err != nil {
		return err
	}
	var folder backupFolder
	if opt.html != "" {
		folder, err = opt.destination()
		if err != nil {
			return err
		}
	}
	if ctx.Err() != nil {
		return errSupportCancel
	}
	inspection, stop := context.WithTimeout(ctx, 45*time.Second)
	defer stop()
	outcomes := supportScan{checks: map[string]string{}, mode: "unknown"}
	outcomes.inspect(inspection, opt.root)
	if ctx.Err() != nil {
		return errSupportCancel
	}
	if inspection.Err() != nil {
		outcomes = supportScan{mode: "unknown", checks: map[string]string{"site": "timeout"}}
	}
	report := outcomes.report(time.Now().UTC().Truncate(time.Minute))
	var summary bytes.Buffer
	if opt.asJSON {
		if json.NewEncoder(&summary).Encode(report) != nil {
			return errSupportOutput
		}
	} else {
		summary.WriteString(report.terminal())
	}
	if opt.html != "" {
		body, err := report.html()
		if err != nil || ctx.Err() != nil || folder.prepare(ctx) != nil || privatefile.WriteExclusive(opt.html, body) != nil ||
			folder.prepare(context.WithoutCancel(ctx)) != nil || syncUpdateDir(folder.path) != nil {
			return errSupportOutput
		}
		if !opt.asJSON {
			summary.WriteString("已在指定私有目录创建独立 HTML 报告。\n")
		}
	}
	if _, err := io.Copy(stdout, &summary); err != nil {
		return errSupportOutput
	}
	if report.Status != "ok" {
		return errSupportAttention
	}
	return nil
}

func (s supportScan) report(now time.Time) supportReport {
	mode := s.mode
	if _, ok := supportModes[mode]; !ok {
		mode = "unknown"
	}
	r := supportReport{Format: "sahara-support-v1", Checked: now, ToolVersion: control.Version, ServiceVersion: "unknown", Mode: mode,
		Status: "ok", Advice: []string{}, Sharing: supportSharing}
	if mode == "offline" {
		r.ServiceVersion = "not_running"
	}
	for _, item := range supportCatalog {
		reason, ok := s.checks[item.key]
		if !ok {
			reason = "not_run"
		}
		value, ok := supportText[reason]
		if !ok {
			reason = "unverified"
			value = supportText[reason]
		}
		r.Checks = append(r.Checks, supportCheck{item.key, value.level, reason})
		if supportRank[value.level] > supportRank[r.Status] {
			r.Status = value.level
		}
	}
	seen := map[string]bool{}
	for _, level := range []string{"critical", "unknown", "warning"} {
		for _, row := range r.Checks {
			if step := supportText[row.Reason].advice; row.Status == level && step != "" && !seen[step] {
				r.Advice = append(r.Advice, step)
				seen[step] = true
			}
		}
	}
	return r
}

func (r supportReport) runtimeLabel() string {
	if r.ServiceVersion == "not_running" {
		return "已停机"
	}
	return "未核验"
}
func (r supportReport) terminal() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Sahara · 本机排障  %s\n%s  %s\n检查工具  %s    运行中程序版本  %s\n", r.Checked.Format("2006-01-02 15:04 UTC"), supportModes[r.Mode], supportLabels[r.Status], r.ToolVersion, r.runtimeLabel())
	for i, c := range r.Checks {
		fmt.Fprintf(&b, "[%s] %s  %s\n", supportLabels[c.Status], supportCatalog[i].name, supportText[c.Reason].text)
	}
	if len(r.Advice) > 0 {
		b.WriteString("\n建议按顺序处理\n")
		for i, step := range r.Advice {
			fmt.Fprintf(&b, "%d. %s\n", i+1, step)
		}
	}
	fmt.Fprintf(&b, "\n%s\n%s\n", supportLimits, r.Sharing)
	return b.String()
}
