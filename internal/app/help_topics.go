package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

// This is an offline index. Describing a command must not execute its
// parser, read credentials, load site configuration or open a listener.
type helpTopic struct {
	Command string `json:"command"`
	GroupZH string `json:"group_zh"`
	GroupEN string `json:"group_en"`
	Manual  string `json:"manual"`
	ZH      string `json:"zh"`
	EN      string `json:"en"`
}

type commandHelp struct {
	helpTopic
	Usage []string `json:"usage"`
}

type helpIndex struct {
	Format   string        `json:"format"`
	Commands []commandHelp `json:"commands"`
}

var publicTopics = []helpTopic{
	{"help", "基础与安装", "Get started", "cli.md", "查看所有用法，按命令或关键词查找手册", "List commands and find examples by topic or keyword"},
	{"version", "基础与安装", "Get started", "local-preview.zh-CN.md", "核对程序与控制库版本", "Check the build and control schema"},
	{"self-test", "基础与安装", "Get started", "self-test.zh-CN.md", "在独立临时站点测试设备", "Exercise this device in a temporary site"},
	{"private-dir", "基础与安装", "Get started", "private-dir.zh-CN.md", "检查或创建私有目录", "Inspect or create a private directory"},
	{"local", "基础与安装", "Get started", "setup-wizard.zh-CN.md", "首次安装、启动、查询或向本机提交示例", "Create or start a personal site, check it or submit a local sample"},
	{"wizard", "基础与安装", "Get started", "setup-wizard.zh-CN.md", "用浏览器安装已核验的程序或配置新站点", "Install a verified program or configure a new site in a browser"},
	{"setup-auto", "基础与安装", "Get started", "setup-auto.zh-CN.md", "新建本机演练站点和分层发布草案", "Create a local simulation site and staged service plan"},
	{"setup", "基础与安装", "Get started", "setup.zh-CN.md", "创建本机三角色站点，暂不启动", "Set up a local site without starting services"},
	{"init", "基础与安装", "Get started", "configuration.md", "为独立部署新建私有配置文件", "Initialize a private standalone configuration file"},
	{"capacity-plan", "基础与安装", "Get started", "capacity-plan.zh-CN.md", "估算容量、离线积压及磁盘预算", "Estimate offline backlog and disk space"},
	{"start", "运行与巡检", "Operate sites", "site-runtime.zh-CN.md", "在前台启动已配置的受管站点", "Run a configured site in the foreground"},
	{"serve", "运行与巡检", "Operate sites", "cli.md", "启动一个指定的服务角色", "Start one selected service role"},
	{"site-autostart", "运行与巡检", "Operate sites", "site-autostart.zh-CN.md", "检查或管理当前用户登录后的自启", "Manage startup for the current user"},
	{"status", "运行与巡检", "Operate sites", "site-runtime.zh-CN.md", "查看本机站点的运行状态", "Read the local site status"},
	{"doctor", "运行与巡检", "Operate sites", "site-runtime.zh-CN.md", "检查停机站点、配置和端口", "Check a stopped site, configuration and ports"},
	{"health", "运行与巡检", "Operate sites", "health-operations.zh-CN.md", "对指定服务执行 HTTP 健康检查", "Check the selected service over HTTP"},
	{"terminal-health", "运行与巡检", "Operate sites", "terminal.md", "核实 SSH 终端快照或本机服务标识", "Check a terminal snapshot or local SSH banner"},
	{"support-report", "运行与巡检", "Operate sites", "support-report.zh-CN.md", "生成脱敏排障报告", "Create a redacted diagnostic report"},
	{"sites-status", "运行与巡检", "Operate sites", "sites-status.zh-CN.md", "按配置查询已授权的多个中心", "Check authorized centers using a monitoring profile"},
	{"sites-history", "运行与巡检", "Operate sites", "sites-status.zh-CN.md", "采样并离线比较多站点历史趋势", "Sample and compare site status history offline"},
	{"pilot", "运行与巡检", "Operate sites", "pilot-acceptance.zh-CN.md", "登记、签收和复核授权试点", "Register, witness and review field acceptance"},
	{"fleet", "运行与巡检", "Operate sites", "fleet.zh-CN.md", "批量登记、设备交付、状态和冷恢复", "Enroll devices, check a batch or perform cold recovery"},
	{"site-retire", "运行与巡检", "Operate sites", "site-retirement.zh-CN.md", "在验证备份后停用、检查或恢复使用", "Disable, check or re-enable a site with a verified backup"},
	{"backup-wizard", "备份与升级", "Backup and upgrade", "site-snapshots.zh-CN.md", "引导完成停机备份、核验和试恢复", "Walk through a stopped-site backup or recovery rehearsal"},
	{"site-snapshot", "备份与升级", "Backup and upgrade", "site-snapshots.zh-CN.md", "加密备份、核验或整站恢复到新目录", "Back up, verify or restore an encrypted site snapshot"},
	{"site-backups", "备份与升级", "Backup and upgrade", "site-snapshots.zh-CN.md", "清点多份备份并复核可用恢复点", "Review backup history and available recovery points"},
	{"control-snapshot", "备份与升级", "Backup and upgrade", "control-snapshot.zh-CN.md", "备份、核验或恢复独立控制中心", "Back up, verify or restore a standalone center"},
	{"backup", "备份与升级", "Backup and upgrade", "recovery-operations.md", "生成中心主库的一致备份", "Create a consistent control database backup"},
	{"checkpoint", "备份与升级", "Backup and upgrade", "checkpoints.zh-CN.md", "定期生成主库检查点或演练恢复", "Run periodic database checkpoints or verify recovery"},
	{"restore", "备份与升级", "Backup and upgrade", "recovery-operations.md", "将主库备份恢复到独立目录", "Restore a database backup into a separate directory"},
	{"control-recovery-verify", "备份与升级", "Backup and upgrade", "recovery-operations.md", "复核已恢复主库的完整性、审计及证据", "Verify a recovered database, audit chain and evidence"},
	{"regional-history", "备份与升级", "Backup and upgrade", "recovery-operations.md", "离线迁移和独立复核区域历史数据库", "Import and independently verify offline regional history"},
	{"regional-review", "备份与升级", "Backup and upgrade", "recovery-operations.md", "初始化专用区域恢复证据权威并独立复核确认", "Initialize a dedicated recovery review authority and verify its checkpoint"},
	{"regional-activity", "备份与升级", "Backup and upgrade", "recovery-operations.md", "停机预览、迁移并核验站内授权状态活动的区域权威", "Migrate and independently verify approved regional internal activities"},
	{"site-recover", "备份与升级", "Backup and upgrade", "site-runtime.zh-CN.md", "停机验证后将 WAL 写回原站点", "Rehearse recovery, then replay WAL into the stopped site"},
	{"upgrade-wizard", "备份与升级", "Backup and upgrade", "site-upgrade.zh-CN.md", "引导将旧站点迁移到新目录", "Walk through a managed site upgrade into a new directory"},
	{"site-upgrade", "备份与升级", "Backup and upgrade", "site-upgrade.zh-CN.md", "备份并升级受管站点的副本", "Back up and upgrade a copy of a managed site"},
	{"control-upgrade", "备份与升级", "Backup and upgrade", "control-upgrade.zh-CN.md", "独立中心的停机预检、迁移与回退", "Check, migrate or roll back a standalone center offline"},
	{"rollback-export", "备份与升级", "Backup and upgrade", "recovery-operations.md", "按指定的 15 版基准生成兼容回退副本", "Prepare a rollback database using a schema 15 baseline"},
	{"update", "备份与升级", "Backup and upgrade", "offline-updates.zh-CN.md", "核对离线签名版本、预检、安装和选版", "Check signed offline updates, preflight, install and select a version"},
	{"directory-review", "人员与权限", "Access and audit", "directory-review.zh-CN.md", "离线核对目录清单与操作员授权", "Reconcile a directory export with operator grants offline"},
	{"operator", "人员与权限", "Access and audit", "operator-access.zh-CN.md", "管理操作员、角色、登录资格和授权历史", "Manage operators, roles, enrollment and access history"},
	{"service-account", "人员与权限", "Access and audit", "service-accounts.zh-CN.md", "管理监控或 SIEM 服务账号", "Manage monitoring and SIEM service accounts"},
	{"verify-audit", "人员与权限", "Access and audit", "recovery-operations.md", "只读复核已有主库的审计链", "Review the existing database audit chain"},
	{"access-baseline", "人员与权限", "Access and audit", "access-baseline.zh-CN.md", "签收和复核灾备前后的授权状态", "Record and verify access before or after recovery"},
	{"site-access-check", "人员与权限", "Access and audit", "site-access-check.zh-CN.md", "比较原站点、备份和已恢复副本的权限", "Compare access in a site, archive and restored copy"},
	{"site-access-proof", "人员与权限", "Access and audit", "site-access-proof.zh-CN.md", "为指定站点备份签发或核对授权证明", "Issue or check access proofs for a site backup"},
	{"storage", "留存和队列", "Retention and queues", "storage-operations.zh-CN.md", "核查容量、留存、存储告警和归档清理", "Check storage, retention, warnings and archived cleanup"},
	{"outbox-verify", "留存和队列", "Retention and queues", "outbox-archive.md", "核对节点待发队列及配套密钥", "Check the delivery queue and its key"},
	{"archive-outbox", "留存和队列", "Retention and queues", "outbox-archive.md", "分段加密归档已持久化的待发队列", "Archive a durable delivery queue in encrypted segments"},
	{"verify-archive", "留存和队列", "Retention and queues", "outbox-archive.md", "用外部检查点核验分段归档", "Verify an archive against an external checkpoint"},
	{"prune-archived-outbox", "留存和队列", "Retention and queues", "outbox-archive.md", "复核归档后清理已覆盖的待发记录", "Prune covered queue records after archive checks"},
	{"restore-archived-outbox", "留存和队列", "Retention and queues", "outbox-archive.md", "从已核验归档重建待发队列", "Restore a delivery queue from verified segments"},
	{"agent-deadletter", "留存和队列", "Retention and queues", "agent-deadletter.zh-CN.md", "审查、封存或经审批处理 Agent 隔离队列", "Review, archive or resolve approved Agent dead letters"},
	{"ai-journal", "留存和队列", "Retention and queues", "ai-journal.zh-CN.md", "加密归档、核验或恢复独立 AI 日志", "Archive, verify or restore an encrypted AI journal"},
	{"ai-backup", "留存和队列", "Retention and queues", "ai-journal.zh-CN.md", "创建 AI 日志数据库快照", "Create an AI journal database snapshot"},
	{"ai-verify", "留存和队列", "Retention and queues", "ai-journal.zh-CN.md", "核验 AI 日志数据库及证据", "Verify an AI journal and evidence"},
	{"ai-migrate", "留存和队列", "Retention and queues", "ai-journal.zh-CN.md", "迁移 AI 日志容量到新文件", "Migrate journal capacity into a new file"},
	{"scenario", "场景与通知", "Scenarios and notifications", "scenario-management.zh-CN.md", "合成、预览、比较和生成业务场景", "Generate, preview and compare synthetic scenarios"},
	{"world", "场景与通知", "Scenarios and notifications", "world-inventory.md", "预览或导入合成资产关系，运行和验收本地合成业务资源", "Review a synthetic asset inventory, run and verify local business resources"},
	{"scenario-verify", "场景与通知", "Scenarios and notifications", "scenario-compiler.md", "核验场景部署包及网关配置", "Verify a scenario bundle and gateway configuration"},
	{"status-template", "场景与通知", "Scenarios and notifications", "status-template-v2/README.zh-CN.md", "生成样例或校验只读状态模板", "Generate or check a read-only status template"},
	{"source-indicators", "场景与通知", "Scenarios and notifications", "offline-source-context.zh-CN.md", "查看已批准离线来源情报的摘要和范围", "Review the scope of approved offline source indicators"},
	{"notification-preview", "场景与通知", "Scenarios and notifications", "notification-policy.zh-CN.md", "预览脱敏告警通知", "Preview redacted alert notifications"},
	{"notification-fingerprint", "场景与通知", "Scenarios and notifications", "notification-policy.zh-CN.md", "在本机计算通知目标的核对摘要", "Compute a local notification destination fingerprint"},
	{"case-key", "调查与交付", "Investigation and reporting", "investigation-cases.md", "新建独立的案件签名密钥和公钥", "Create a dedicated case signing key pair"},
	{"case-verify", "调查与交付", "Investigation and reporting", "investigation-cases.md", "离线验签并复算案件导出", "Verify a signed case export and recompute rules"},
	{"case-compare", "调查与交付", "Investigation and reporting", "case-comparison.zh-CN.md", "离线对照同案的两份签名导出", "Compare two signed exports of the same case offline"},
	{"quarantine", "调查与交付", "Investigation and reporting", "quarantine.zh-CN.md", "对批准的本地样本做加密检疫、复核和到期管理", "Store and review approved samples in offline quarantine"},
	{"report", "调查与交付", "Investigation and reporting", "operations-reports.zh-CN.md", "生成日周月运营报告或验证已发布报告", "Prepare or verify daily, weekly and monthly reports"},
	{"verify-report", "调查与交付", "Investigation and reporting", "cli.md", "核验调查或独立试验报告", "Verify an investigation or trial report"},
	{"analytics", "调查与交付", "Investigation and reporting", "analytics.zh-CN.md", "汇总脱敏事件并按时段和协议查询趋势", "Summarize redacted events and query trends by time and protocol"},
	{"siem", "调查与交付", "Investigation and reporting", "siem-delivery.zh-CN.md", "拉取、核对或交付脱敏 SIEM 数据", "Pull, check or deliver redacted SIEM records"},
	{"fact-benchmark", "独立研究", "Research", "fact-benchmark.zh-CN.md", "离线复验合成蜜罐告警的事实与研判质量", "Replay synthetic honeypot alerts and check review quality offline"},
	{"study-baseline", "独立研究", "Research", "behavior-study.zh-CN.md", "用授权的正常任务汇总做离线行为评测", "Score an offline baseline on approved task summaries"},
	{"trial", "独立研究", "Research", "agent-boundary-trials.zh-CN.md", "登记、接纳、封存及核验独立签名试验", "Register, accept, seal and verify signed research trials"},
	{"defense-lab", "独立研究", "Research", "defense-lab.md", "在隔离材料上复核防御策略和历史", "Compare defensive policies and history offline"},
	{"defense-review", "独立研究", "Research", "defense-review.md", "准备人工复核、检查队列及审计", "Prepare a human review and check its queue or audit"},
	{"advise", "独立研究", "Research", "operator-advice.md", "为授权的本机候选建议排序", "Rank approved operator advice locally"},
}

var errTopicUsage = errors.New("usage: sahara help [COMMAND | --list | --find WORD] [--json]")

func helpQuery(args []string) (exact, query string, asJSON bool, err error) {
	if len(args) > 3 {
		return "", "", false, errTopicUsage
	}
	fields := []string{}
	for _, x := range args {
		if x == "--json" && !asJSON {
			asJSON = true
			continue
		}
		fields = append(fields, x)
	}
	switch {
	case len(fields) == 0, len(fields) == 1 && fields[0] == "--list":
	case len(fields) == 1 && fields[0] != "" && !strings.HasPrefix(fields[0], "-"):
		exact = fields[0]
	case len(fields) == 2 && fields[0] == "--find":
		query = strings.ToLower(strings.TrimSpace(fields[1]))
		if query == "" || strings.HasPrefix(query, "-") || !utf8.ValidString(query) || utf8.RuneCountInString(query) > 64 ||
			strings.IndexFunc(fields[1], unicode.IsControl) >= 0 {
			return "", "", false, errTopicUsage
		}
	default:
		return "", "", false, errTopicUsage
	}
	return exact, query, asJSON, nil
}

// The displayed synopsis and the individual command guides share the same
// flag strings. External material and search text never become output.
func helpSynopses() map[string][]string {
	var usage strings.Builder
	writeUsage(&usage)
	m := map[string][]string{}
	for _, line := range strings.Split(usage.String(), "\n") {
		line = strings.TrimSpace(line)
		if text, ok := strings.CutPrefix(line, "sahara "); ok {
			command, _, _ := strings.Cut(text, " ")
			m[command] = append(m[command], line)
		}
	}
	return m
}

func runHelp(args []string, out io.Writer) error {
	if len(args) == 0 {
		writeUsage(out)
		return nil
	}
	exact, query, asJSON, err := helpQuery(args)
	if err != nil {
		return err
	}
	index := helpIndex{Format: "sahara-command-index-v1"}
	usage := helpSynopses()
	for _, item := range publicTopics {
		if exact != "" && item.Command != exact {
			continue
		}
		item.Manual = "docs/" + item.Manual
		entry := commandHelp{helpTopic: item, Usage: usage[item.Command]}
		if query != "" {
			values := []string{item.Command, item.GroupZH, item.GroupEN, item.ZH, item.EN, item.Manual}
			if !strings.Contains(strings.ToLower(strings.Join(values, "\n")), query) {
				continue
			}
		}
		index.Commands = append(index.Commands, entry)
	}
	if len(index.Commands) == 0 {
		return errors.New("未找到公开命令。使用 sahara help --list 查看目录。 No matching command. Try sahara help --list")
	}
	if asJSON {
		return json.NewEncoder(out).Encode(index)
	}
	var b strings.Builder
	last := ""
	for _, h := range index.Commands {
		if last != h.GroupZH {
			if last != "" {
				b.WriteByte('\n')
			}
			fmt.Fprintf(&b, "%s / %s\n", h.GroupZH, h.GroupEN)
			last = h.GroupZH
		}
		fmt.Fprintf(&b, "  %-25s %s\n  %-25s %s\n", h.Command, h.ZH, "", h.EN)
		if exact != "" {
			b.WriteByte('\n')
			for _, line := range h.Usage {
				fmt.Fprintf(&b, "  %s\n", line)
			}
			fmt.Fprintf(&b, "\n手册 / Guide  %s\n", h.Manual)
		}
	}
	if exact == "" {
		b.WriteString("\n查看用法 / Usage  sahara help COMMAND\n查找 / Find      sahara help --find WORD\n")
	}
	_, err = io.WriteString(out, b.String())
	return err
}
