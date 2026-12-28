package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

const historyUsage = `sahara sites-history init --config FILE.sites.json --history NEW_DIR --key NEW.sites-history.key --every 15m [--slots 168]
sahara sites-history sample --config FILE.sites.json --history DIR --key FILE.sites-history.key
sahara sites-history report --history DIR --key FILE.sites-history.key [--last 24] [--through SLOT] [--html NEW.html]
All modes accept [--json] [--language zh|en]. Only sample contacts the configured monitor endpoints, once per invocation.
仅 sample 每次访问一次已配置的监控接口。init 和 report 离线运行。不会安装定时任务。
--every 1m..24h in whole minutes · --slots 2..1008 · --last 1..168 · --through selects the final observed or elapsed slot (1-based).
周期按整分钟指定。序号从 1 开始，窗口默认最近 24 个已采样或已结束的时段。缺失时段不补写。`

var errHistoryUsage = errors.New("invalid sites-history options. See sites-history --help")

type historyOptions struct {
	mode, config, dir, key, html, language string
	every                                  time.Duration
	slots, last, through                   int
	json                                   bool
}

func (o historyOptions) text(zh, en string) string {
	if o.language == "en" {
		return en
	}
	return zh
}

func parseHistoryOptions(args []string) (historyOptions, error) {
	o := historyOptions{slots: 168, last: 24, language: "zh"}
	if len(args) == 0 {
		return o, errHistoryUsage
	}
	o.mode = args[0]
	if o.mode == "--help" || o.mode == "-h" || o.mode == "help" {
		return o, flag.ErrHelp
	}
	if o.mode != "init" && o.mode != "sample" && o.mode != "report" {
		return o, errHistoryUsage
	}
	flags := flag.NewFlagSet("sites-history", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	seen := map[string]bool{}
	add := func(name string, set func(string) bool) {
		flags.Func(name, "", func(v string) error {
			if seen[name] || strings.TrimSpace(v) == "" || !set(v) {
				return errHistoryUsage
			}
			seen[name] = true
			return nil
		})
	}
	path := func(name string, p *string) { add(name, func(v string) bool { *p = v; return true }) }
	number := func(name string, p *int, lo, hi int) {
		add(name, func(v string) bool {
			n, err := strconv.Atoi(v)
			if err != nil || strconv.Itoa(n) != v || n < lo || n > hi {
				return false
			}
			*p = n
			return true
		})
	}
	path("history", &o.dir)
	path("key", &o.key)
	path("language", &o.language)
	flags.BoolFunc("json", "", func(v string) error {
		if v != "true" || o.json {
			return errHistoryUsage
		}
		o.json = true
		return nil
	})
	if o.mode != "report" {
		path("config", &o.config)
	}
	switch o.mode {
	case "init":
		number("slots", &o.slots, 2, maxHistorySlots)
		add("every", func(v string) bool {
			d, err := time.ParseDuration(v)
			o.every = d
			return err == nil && d >= time.Minute && d <= 24*time.Hour && d%time.Minute == 0
		})
	case "report":
		number("last", &o.last, 1, maxHistoryWindow)
		number("through", &o.through, 1, maxHistorySlots)
		path("html", &o.html)
	}
	err := flags.Parse(args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return o, err
	}
	if err != nil || flags.NArg() != 0 || o.dir == "" || o.key == "" || o.mode != "report" && o.config == "" || o.mode == "init" && o.every == 0 ||
		o.language != "zh" && o.language != "en" {
		return o, errHistoryUsage
	}
	return o, nil
}

type historyReceipt struct {
	Format string    `json:"format"`
	Action string    `json:"action"`
	Sites  int       `json:"sites"`
	At     time.Time `json:"at"`
	Every  int64     `json:"interval_seconds,omitempty"`
	Slots  int       `json:"planned_slots,omitempty"`
	Slot   int       `json:"recorded_slot,omitempty"`
	Review bool      `json:"needs_review"`
}

func runSitesHistory(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	o, err := parseHistoryOptions(args)
	if errors.Is(err, flag.ErrHelp) {
		_, err = fmt.Fprintln(stdout, historyUsage)
		return err
	}
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if o.mode == "report" {
		return o.show(ctx, stdout)
	}
	result := historyReceipt{Format: "sahara-sites-history-receipt-v1", Action: o.mode}
	switch o.mode {
	case "init":
		p, err := o.create(ctx, time.Now())
		if err != nil {
			return err
		}
		result.Sites, result.At, result.Every, result.Slots = len(p.Sites), time.Unix(p.Created, 0).UTC(), p.Every, p.Slots
	case "sample":
		e, err := o.sample(ctx, time.Now)
		if err != nil {
			return err
		}
		result.Sites, result.At, result.Slot = len(e.Sites), time.Unix(e.Started, 0).UTC(), e.Slot
		for _, r := range e.Sites {
			if r.Site.Status != "ok" || r.Version == "" || r.Membership == "" {
				result.Review = true
			}
		}
	}
	if o.json {
		err = json.NewEncoder(stdout).Encode(result)
	} else if o.mode == "init" {
		_, err = fmt.Fprintf(stdout, o.text("已建立本地计划  %d 个中心  每 %d 秒一个时段  共 %d 个时段  %s\n请手动运行 sample 采集首个时段。\n", "Local plan initialized  %d centers  %d seconds per slot  %d slots  %s\nRun sample manually for the first slot.\n"), result.Sites, result.Every, result.Slots, result.At.Format(time.RFC3339))
	} else {
		_, err = fmt.Fprintf(stdout, o.text("已保存第 %d 个时段  %d 个中心  %s\n", "Recorded slot %d  %d centers  %s\n"), result.Slot, result.Sites, result.At.Format(time.RFC3339))
	}
	if err != nil {
		return err
	}
	if result.Review {
		return errHistoryReview
	}
	return nil
}

func (o historyOptions) show(ctx context.Context, stdout io.Writer) error {
	var output sitesOutputTarget
	if o.html != "" {
		var err error
		output, err = planSitesOutput(o.html)
		dir, dirErr := fleetAdminPath(o.dir, false)
		if err != nil || dirErr != nil || snapshotUnder(dir, output.path) {
			return errSitesOutput
		}
	}
	r, err := o.report(ctx, time.Now())
	if err != nil {
		return err
	}
	if o.html != "" {
		content, err := o.htmlReport(r)
		if err != nil || output.write(ctx, content) != nil {
			return errSitesOutput
		}
	}
	if o.json {
		if err := json.NewEncoder(stdout).Encode(r); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintf(stdout, o.text("多中心历史  时段 %d–%d  已记录 %d  漏采 %d  %s\n", "Sites history  slots %d–%d  recorded %d  missing %d  %s\n"), r.First, r.Last, r.Recorded, len(r.Missing), r.Generated.Format(time.RFC3339)); err != nil {
			return err
		}
		if r.Due != 0 {
			if _, err := fmt.Fprintf(stdout, o.text("当前第 %d 个时段尚未采样。\n", "Current slot %d has not yet been sampled.\n"), r.Due); err != nil {
				return err
			}
		}
		for _, s := range r.Sites {
			current := "awaiting"
			if len(s.Points) > 0 {
				current = s.Points[len(s.Points)-1].Transition
			}
			if _, err := fmt.Fprintf(stdout, o.text("%-18s 正常 %d  关注 %d  严重 %d  未核验 %d  转为正常 %d  %s\n", "%-18s OK %d  warnings %d  critical %d  unknown %d  returns to OK %d  %s\n"), s.Alias, s.OK, s.Warning, s.Critical, s.Unknown, s.Recovered, o.label(current)); err != nil {
				return err
			}
			if len(s.Points) > 0 {
				if err := o.latest(stdout, s.Points[len(s.Points)-1]); err != nil {
					return err
				}
			}
		}
	}
	if r.Review {
		return errHistoryReview
	}
	return nil
}

// Keep the final slot visible even when it was missed. Searching backwards
// for a successful sample could make a stale measurement look current.
func (o historyOptions) latest(stdout io.Writer, p historyPoint) error {
	var line strings.Builder
	fmt.Fprintf(&line, "  #%d  %s", p.Slot, o.label(p.Status))
	if len(p.Issues) > 0 {
		fmt.Fprintf(&line, "  %s", o.labels(p.Issues))
	}
	if len(p.Limits) > 0 {
		fmt.Fprintf(&line, "  %s", o.labels(p.Limits))
	}
	if s := p.Snapshot; s != nil {
		var d historyDelta
		if p.Change != nil {
			d = *p.Change
		}
		fmt.Fprintf(&line, o.text("\n  主库可用 %s (Δ %s)", "\n  Primary free %s (Δ %s)"), historySpace(s.PrimaryFree), historyChange(d.Primary, true))
		if q := s.Readings; q != nil {
			fmt.Fprintf(&line, o.text("  普通事件 %d/%d (Δ %s)  待送达 %s (Δ %s)  死信 %d (Δ %s)", "  Events %d/%d (Δ %s)  Pending %s (Δ %s)  Dead letters %d (Δ %s)"),
				q.Ordinary.Used, q.Ordinary.Limit, historyChange(d.Ordinary, false), historyCount(q.Pending), historyChange(d.Pending, false), q.Dead, historyChange(d.Dead, false))
		}
	}
	_, err := fmt.Fprintln(stdout, line.String())
	return err
}
