package opsreport

import (
	"fmt"
	"strings"
)

func (r *Report) populate(cur, prev, snap counts) {
	r.section("留存活动与证据覆盖", cur, prev,
		dimension{"events", "交互事件", ""}, dimension{"sessions", "涉及会话", ""}, dimension{"nodes", "出现交互的节点", ""},
		dimension{"evidence", "带非空密文的交互", "events"}, dimension{"assessed", "有可识别风险等级", "events"},
		dimension{"unassessed", "风险未知", "events"}, dimension{"ssh_closed", "另计的 SSH 关闭记录", ""},
		dimension{"agent", "另计的内部 Agent 事件", ""})
	r.section("交互协议与服务", cur, prev,
		dimension{"protocol_http", "HTTP（其余）", "events"}, dimension{"protocol_ssh", "SSH", "events"},
		dimension{"protocol_mcp", "可明确归类的 MCP", "events"}, dimension{"protocol_ai_api", "AI API", "events"},
		dimension{"protocol_redis", "Redis", "events"}, dimension{"protocol_mysql", "MySQL", "events"},
		dimension{"protocol_ftp", "FTP", "events"}, dimension{"protocol_smtp", "SMTP", "events"},
		dimension{"protocol_other", "其他或未知", "events"})
	r.section("权限风险与运营活动", cur, prev,
		dimension{"risk_high", "高风险", "assessed"}, dimension{"risk_medium", "中风险", "assessed"},
		dimension{"risk_low", "低风险", "assessed"}, dimension{"denied", "其中已验证的写入拒绝", "assessed"},
		dimension{"alerts_new", "创建告警", ""}, dimension{"notifications_new", "创建通知投递任务", ""},
		dimension{"cases_new", "创建案件", ""}, dimension{"cases_closed", "执行结案操作", ""})
	r.section("审计记录中的操作", cur, prev,
		dimension{"evidence_requested", "申请读取证据", ""}, dimension{"evidence_approved", "批准申请", ""},
		dimension{"evidence_rejected", "拒绝申请", ""}, dimension{"evidence_revoked", "撤销批准", ""},
		dimension{"operator_denied", "拒绝操作员越权请求", ""}, dimension{"retention_pruned", "留存清理记录", ""})
	r.section("当前告警与案件队列", snap, nil,
		dimension{"alerts_open", "未确认告警", "alerts_all"}, dimension{"alerts_acknowledged", "已确认告警", "alerts_all"},
		dimension{"alerts_closed", "已关闭告警", "alerts_all"}, dimension{"alerts_unknown", "其他告警状态", "alerts_all"},
		dimension{"queue_unassigned", "待分派案件", "queue_all"}, dimension{"queue_assigned", "已分派在办案件", "queue_all"},
		dimension{"queue_closed", "已结案件", "queue_all"})
	r.section("当前通知投递状态", snap, nil,
		dimension{"delivery_pending", "待投递", "delivery_all"}, dimension{"delivery_sending", "发送中", "delivery_all"},
		dimension{"delivery_delivered", "端点返回成功", "delivery_all"}, dimension{"delivery_dead_letter", "死信", "delivery_all"},
		dimension{"delivery_replay_approval", "重放待审批", "delivery_all"}, dimension{"delivery_canceled", "已取消", "delivery_all"},
		dimension{"delivery_retraction_pending", "撤回中", "delivery_all"}, dimension{"delivery_retraction_failed", "撤回失败", "delivery_all"},
		dimension{"delivery_retracted", "已撤回", "delivery_all"}, dimension{"delivery_unknown", "其他或未知", "delivery_all"})
	r.section("当前未到期的证据申请", snap, nil,
		dimension{"requests_pending", "待审批", "requests_all"}, dimension{"requests_approved", "已批准", "requests_all"},
		dimension{"requests_rejected", "已拒绝", "requests_all"}, dimension{"requests_revoked", "已撤销", "requests_all"},
		dimension{"requests_unknown", "状态未知", "requests_all"})
	r.section("调查耗时（首次留存结案）", cur, prev,
		dimension{"cases_first_closed", "首次结案样本数", ""}, dimension{"case_close_seconds", "从建案到首次结案，累计秒数", ""})
	r.section("当前传感器与数据库容量", snap, nil,
		dimension{"sensors", "有心跳记录的传感器", ""}, dimension{"sensors_fresh", "90 秒内有心跳的传感器", "sensors"},
		dimension{"sensors_pending", "最后一次心跳报告的待处理总数", ""},
		dimension{"storage_bytes", "SQLite 主库逻辑分配字节", ""}, dimension{"storage_free_bytes", "SQLite 可复用空闲页字节", ""})
	if r.RegressionLedger {
		r.section("防御回归记录", cur, prev,
			dimension{"regression_created", "创建回归任务", ""}, dimension{"regression_runs", "记录运行次数", ""},
			dimension{"regression_pass", "运行通过", "regression_runs"}, dimension{"regression_fail", "运行未通过", "regression_runs"},
			dimension{"regression_unknown", "运行结论未知", "regression_runs"}, dimension{"regression_signoffs", "签收操作", ""},
			dimension{"regression_releases", "发布登记", ""}, dimension{"regression_followups", "发布后复核登记", ""})
		r.section("当前留存防御回归", snap, nil, dimension{"regression_records", "留存任务数", ""})
	}
	comparison := "历史统计受清理和延迟到达影响。对照期为紧邻本期之前的同等日历天数，留存不足时不可据此推断变化幅度。"
	if c := r.Window.Calendar; c != nil {
		comparison = fmt.Sprintf("对照期为上一个完整自然周期，共 %d 天。本期共 %d 天。数量差为本期减去对照期。时长、留存和延迟到达情况可能不同，不能仅按总量判断趋势。", c.PreviousDays, r.Window.Days)
	}
	r.Notes = []string{
		"按中心入库时间统计留存交互。独立 AI 日志、原始网络流量与节点未上送数据不在范围内。无记录时，不能断定没有访问。",
		"中心没有持久化全部接纳拒绝次数，接纳率未知。出现交互的节点数和有记录的日期数无法证明在线时长或完整采集。",
		"风险分母仅含当前版本可识别为高、中、低的决策。密文存在不代表已验证或可解密。分母为零时比例未知。",
		"协议按会话传输和可识别的事件目标互斥归类。仅 MCP 恢复操作与工作流回执可以单列，其余经 HTTP 承载的 MCP 请求可能落在 HTTP。",
		comparison,
		"快照取生成时全部留存状态，与所选历史窗口分开。端点返回成功不代表下游处理完成。申请和审批按操作次数统计，可能跨期。",
	}
	r.Notes = append(r.Notes,
		"调查耗时按首次留存结案的时间归期；累计秒数除以样本数可得平均时间，积压及已清理历史不在此估计范围。各样本秒数向下取整。",
		"心跳状态和主库页数为生成时快照；待处理数可能源于过期心跳，数据库容量不包含 WAL、备份或其他服务文件。")
	if r.RegressionLedger {
		r.Notes = append(r.Notes, "防御回归按留存记录的操作时间统计，运行结果取各次运行自身的结论。运营报告不执行独立回放验证，且任务受既有留存范围限制。")
	} else {
		r.Notes = append(r.Notes, "当前库没有启用防御回归账本，回归结果未知。")
	}
	if c := r.Window.Calendar; c != nil && len(c.SkippedDates) > 0 {
		r.Notes = append(r.Notes, "本期或对照期内，时区规则跳过了 "+strings.Join(c.SkippedDates, "、")+"。这些日期未计入天数，也未列为零交互。")
	}
	if r.Window.Partial {
		r.Notes = append([]string{"本期包含尚未结束的今天，末日仅统计至生成时刻。对照期为完整日。"}, r.Notes...)
	}
	if r.Earliest == nil || r.Earliest.After(r.Window.PreviousStart) {
		r.Notes = append(r.Notes, "最早可见交互晚于对照期起点或尚无交互。无法区分未部署、无流量与已清理。")
	}
}
