package app

import (
	"fmt"
	"io"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/store"
)

type preflightReport struct {
	Format      string           `json:"format"`
	Checked     time.Time        `json:"checked_at"`
	Tool        string           `json:"tool_version"`
	Platform    string           `json:"platform"`
	Supported   int              `json:"supported_control_schema"`
	Status      string           `json:"status"`
	Changed     bool             `json:"changed"`
	Authorized  bool             `json:"authorized"`
	Site        string           `json:"site"`
	Database    string           `json:"database"`
	SiteSchema  int              `json:"base_control_schema,omitempty"`
	Locks       string           `json:"role_locks"`
	Login       string           `json:"current_user_autostart"`
	Running     string           `json:"running_program"`
	Program     string           `json:"invoked_vs_selected"`
	Trust       string           `json:"trust"`
	Bundle      preflightVersion `json:"bundle"`
	Delivery    string           `json:"bundle_vs_cache"`
	Cache       string           `json:"cache"`
	StagedCount int              `json:"staged_count"`
	Staged      preflightVersion `json:"latest_candidate"`
	Root        string           `json:"version_root"`
	Highest     uint64           `json:"highest_installed_sequence"`
	Selected    preflightVersion `json:"selected"`
	Pending     preflightVersion `json:"pending"`
	Previous    preflightVersion `json:"previous"`
	Rollback    string           `json:"rollback"`
	Action      string           `json:"action"`
	Target      string           `json:"approved_inputs_vs_target"`
	Space       []preflightSpace `json:"space"`
	Blockers    []string         `json:"blockers"`
	Notes       []string         `json:"notes"`
	Next        string           `json:"next"`
	Deferred    []string         `json:"after_stop"`
}

func newPreflightReport(o preflightOptions) preflightReport {
	scope := func(path string) string {
		if path == "" {
			return "not_supplied"
		}
		return "unavailable"
	}
	r := preflightReport{
		Format: "sahara-update-preflight-v1", Checked: time.Now().UTC(), Tool: control.Version,
		Platform: runtime.GOOS + "/" + runtime.GOARCH, Supported: store.SchemaVersion,
		Site: "unavailable", Database: "unavailable", Locks: "unavailable", Login: "unavailable",
		Running: "not_checked", Trust: scope(o.trustFile), Cache: scope(o.cache), Root: scope(o.root),
		Delivery: scope(o.bundle), Program: scope(o.root), Rollback: scope(o.root), Action: o.action, Target: scope(o.action),
		Blockers: []string{}, Notes: []string{}, Space: []preflightSpace{},
		Deferred: []string{"stop_and_login", "doctor", "encrypted_backup", "offline_preview"},
	}
	if o.action == "" {
		r.Action = "overview"
	}
	r.Staged.State = r.Cache
	r.Bundle.State = r.Delivery
	r.Selected.State, r.Pending.State, r.Previous.State = r.Root, r.Root, r.Root
	return r
}

func (r *preflightReport) block(code string) {
	if !slices.Contains(r.Blockers, code) {
		r.Blockers = append(r.Blockers, code)
	}
}

func (r *preflightReport) note(code string) {
	if !slices.Contains(r.Notes, code) {
		r.Notes = append(r.Notes, code)
	}
}

func (r *preflightReport) finish(o preflightOptions) {
	if r.Root == "checked" || r.Root == "not_registered" {
		switch {
		case r.Previous.Sequence == 0:
			r.Rollback = "not_registered"
		case r.Pending.Sequence != 0:
			r.Rollback = "pending"
		case r.Previous.State != "current":
			r.Rollback = "policy_blocked"
		default:
			r.Rollback = "record_only"
		}
	}
	switch {
	case len(r.Blockers) > 0:
		r.Status = "blocked"
		r.Next = "resolve"
	case o.action != "":
		r.Status = "review_after_stop"
		r.Next = "stop_and_login"
	case o.cache == "":
		r.Status = "site_only"
		r.Next = "obtain_trust"
	default:
		r.Status = "inventory"
		switch {
		case r.Delivery == "new":
			r.Next = "verify_stage"
		case r.Staged.Sequence == 0:
			r.Next = "obtain_delivery"
		case o.root == "":
			r.Next = "obtain_head"
		case r.Staged.Sequence > r.Highest && r.Staged.State == "current":
			r.Next = "plan_install"
		case r.Pending.Sequence != 0 && r.Pending.Sequence == r.Staged.Sequence && r.Pending.State == "current":
			r.Next = "plan_activate"
		case r.Rollback == "record_only":
			r.Next = "keep_or_review"
		case r.Pending.Sequence != 0 || r.Selected.State != "current":
			r.Next = "obtain_delivery"
		default:
			r.Next = "keep"
		}
	}
}

// All terminal messages come from fixed classifications. Never include raw
// errors, paths, site/actor names, custom flag values or unverified versions.
var preflightLabels = map[string]string{
	"unavailable": "无法核实", "not_checked": "未检查", "not_supplied": "未提供", "not_registered": "未登记", "not_applicable": "不适用",
	"site_only": "仅检查站点", "inventory": "仅清点材料", "review_after_stop": "须停机复核", "blocked": "有阻塞项",
	"none_observed": "未观察到角色锁，不能据此判断已停机", "observed": "观察到角色锁", "base_file": "只读主文件", "base_only": "只读主文件，可能落后于在线状态",
	"absent": "未登记", "registered": "已登记", "unsupported": "本平台无内置登记", "unverified": "无法核实", "conflict": "冲突", "incomplete": "不完整",
	"matched": "相符", "checked": "已核对", "same_bytes": "程序字节一致", "different": "程序字节不同",
	"current": "符合当前策略", "schema_mismatch": "库版本不符", "future": "尚未生效", "expired": "已过期", "inactive_key": "签署密钥不再生效", "not_newer": "未高于当前程序",
	"new": "新交付", "already_staged": "已暂存", "replay": "未递增", "full": "已达上限",
	"pending": "有待选版本，禁止回退", "policy_blocked": "不符合当前回退策略", "record_only": "有符合策略的前版记录，仍需独立批准及停机复核",
	"overview": "清点", "install": "安装", "activate": "选版", "rollback": "回退",
	"site": "站点", "cache": "缓存", "versions": "版本目录", "temporary": "试恢复临时卷",
}

var preflightAdvice = map[string]string{
	"site_path":        "请指定含 site.json 的现有私有站点。使用本机规范绝对路径，排除链接、嵌套站点及非受管目录。",
	"retired":          "站点已退役或标记异常。保留原目录并按退役手册处理。",
	"scope":            "配置含独立部署或站外引用。请审核部署类型与专用备份方案，不要直接切换受管程序。",
	"environment":      "当前进程启用了外部 AI 日志配置。请使用受管站点的独立环境重查。",
	"temporary":        "临时卷无法核实或与站点、缓存、版本目录重叠。请为当前终端选择独立的本机临时目录。",
	"profile":          "三个角色的私有配置或锁状态无法核实。核对本机权限，停机后用 doctor 检查。",
	"database":         "主库版本或权限无法核实。请保留主库及所有旁文件，停机后核对。",
	"upgrade_site":     "旧站点须先按 upgrade-wizard 或 site-upgrade 迁移至新目录。不要用程序选版替代迁移。",
	"schema":           "站点主库版本与检查工具不符。请核对兼容版本及离线迁移方案。",
	"login":            "请核查当前用户的 site-autostart 登记及权限。变更程序前须按手册确认移除，勿直接编辑或覆盖冲突项。",
	"online":           "仅观察主库基线，未合并或改动 WAL。停机后复核实际版本并保留所有旁文件。",
	"space":            "空间不足或不可读。核对相关卷的可用空间、配额和权限，另计加密备份与试恢复空间。",
	"material_paths":   "请分开放置私有交付目录、信任文件、缓存及版本目录。排除链接、路径重叠、权限与父目录问题。",
	"trust":            "信任文件或独立指纹无效。向获授权的发行方重新核实，勿采用随包指纹。",
	"root":             "首次安装须选全新子目录并用 new。已有目录必须使用独立留存的最新回执头。",
	"cache":            "缓存被占用、权限异常或历史不完整。待暂存结束后重查，勿清空记录。",
	"cached_program":   "最新缓存的本机程序或签名材料异常。请保留现场并复核可信副本。",
	"staged_policy":    "最新缓存不满足本机新安装或选版策略。已选和前版另按已安装策略判断。",
	"signature":        "交付清单、分离签名或签署者无法核实。请核对完整的正式交付件。",
	"bundle":           "发布来源、校验清单或本机程序不符。向发行方核对完整材料。",
	"bundle_policy":    "交付件不满足新版本、库版本、签名密钥或有效期要求，请核准时间和交付记录。",
	"already_staged":   "同一交付已暂存。用 update status 复核，勿重复暂存。",
	"replay":           "交付版本、发布时间或序号未递增。保留完整历史，核对最新交付件。",
	"capacity":         "记录已达上限。保留完整历史，联系维护人员，勿重置目录。",
	"journal":          "版本回执、已安装文件或独立回执头不符。核对原站点、路径、审计密钥和最新回执。",
	"selection_policy": "已选记录不再符合当前策略，不能据此启动。请核实新版本。",
	"superseded":       "待选版本已被更新的缓存取代。请核对最新候选。",
	"pending":          "存在待选版本，不能回退。请按独立核准的选版计划处理。",
	"stage_first":      "请先单独核验并暂存目标交付，再对缓存中的最高序号预检。",
	"sequence":         "安装目标须是最高缓存序号，且高于历史最高安装序号。",
	"choice":           "选择或独立程序摘要不符。核对目标平台、序号、待选状态和前版记录。",
	"target_policy":    "目标不再满足策略。核对有效期、密钥轮换、库版本和目标程序版本。",
	"changed":          "检查期间材料或站点发生变化。暂停并发变更，核对独立记录后重查。",
	"interrupted":      "检查中断。请重新预检。",
	"resolve":          "先处理阻塞项，再运行同一预检。别改动站点或版本记录。",
	"obtain_trust":     "先从独立渠道核准信任清单与指纹，带上 --cache、--trust 和 --trust-sha256 再查。",
	"obtain_delivery":  "请取得有效的签名稳定版，带上 --bundle 核实交付。",
	"verify_stage":     "先按手册分别执行 update verify 和 update stage，再复查。",
	"obtain_head":      "提供 --root 和独立留存的 --head 核对记录。仅首次安装可用 new。",
	"plan_install":     "取得独立批准的序号和本平台摘要后，用 --action install 核对安装目标。",
	"plan_activate":    "核准序号和本平台摘要后，用 --action activate 核对待选版本。",
	"keep_or_review":   "保留已选版。确需回退时先独立核准前版，再用 --action rollback 核对。",
	"keep":             "保留现有选择。新交付须同时递增版本和序号。",
	"stop_and_login":   "安排停机，核实全部写入已停止、端口已释放和自启已移除。",
	"doctor":           "用 doctor 核对站点及库版本，核实所需空间与权限。",
	"encrypted_backup": "用 site-snapshot 制作当前状态的加密备份并独立保管密钥，预留试恢复空间。",
	"offline_preview":  "用同一操作及快照先做不带 --confirm 的停机预检。需独立核准后另行确认并留存回执。",
}

func (r preflightReport) print(out io.Writer) error {
	var b strings.Builder
	label := func(code string) string {
		if s := preflightLabels[code]; s != "" {
			return s
		}
		return "无法核实"
	}
	fmt.Fprintf(&b, "离线更新预检 · %s · %s\n本次程序 %s  %s，支持控制库 %d。未检查运行中进程的版本。\n", label(r.Action), label(r.Status), r.Tool, r.Platform, r.Supported)
	fmt.Fprintf(&b, "受管站点 %s", label(r.Site))
	if r.SiteSchema != 0 {
		fmt.Fprintf(&b, "，主库 %d（%s）", r.SiteSchema, label(r.Database))
	}
	fmt.Fprintf(&b, "\n角色锁 %s。当前用户自启 %s。\n", label(r.Locks), label(r.Login))
	fmt.Fprintf(&b, "信任清单 %s，缓存 %s，版本目录 %s。\n", label(r.Trust), label(r.Cache), label(r.Root))
	version := func(name string, v preflightVersion) {
		fmt.Fprintf(&b, "%s  %s", name, label(v.State))
		if v.Sequence != 0 {
			fmt.Fprintf(&b, "  %s，序号 %d，库 %d，到期 %s", v.Version, v.Sequence, v.Schema, v.Expires)
		}
		b.WriteByte('\n')
	}
	version("交付包", r.Bundle)
	version("最新缓存", r.Staged)
	version("已选", r.Selected)
	version("待选", r.Pending)
	version("上一版", r.Previous)
	fmt.Fprintf(&b, "回退记录 %s。本次程序与已选程序对比 %s。\n", label(r.Rollback), label(r.Program))
	if r.Action != "overview" {
		fmt.Fprintf(&b, "目标与独立输入 %s。\n", label(r.Target))
	}
	for _, s := range r.Space {
		fmt.Fprintf(&b, "%s空间 ", label(s.Use))
		if s.State == "unavailable" {
			b.WriteString("无法核实")
		} else {
			fmt.Fprintf(&b, "可用 %d MiB", s.Free)
		}
		if s.Use == "temporary" && s.Minimum > 0 {
			fmt.Fprintf(&b, "，至少预留 %d MiB，另计归档及解密副本", s.Minimum)
		} else if s.Minimum > 0 {
			fmt.Fprintf(&b, "，单次程序复制至少约 %d MiB", s.Minimum)
		}
		if s.State == "insufficient" {
			b.WriteString("（不足）")
		}
		b.WriteByte('\n')
	}
	for _, code := range r.Blockers {
		fmt.Fprintln(&b, "阻塞", preflightAdvice[code])
	}
	for _, code := range r.Notes {
		fmt.Fprintln(&b, "注意", preflightAdvice[code])
	}
	fmt.Fprintln(&b, "下一步", preflightAdvice[r.Next])
	fmt.Fprintln(&b, "变更前仍需逐项核实")
	for _, code := range r.Deferred {
		fmt.Fprintln(&b, " ·", preflightAdvice[code])
	}
	fmt.Fprintln(&b, "仅本机只读检查。未解密备份、授权、安装、选版或启动。")
	_, err := io.WriteString(out, b.String())
	return err
}
