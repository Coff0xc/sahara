package investigation

import (
	"context"
	"database/sql"
	"fmt"
)

type assessmentPoint struct {
	Code    string  `json:"code"`
	Label   string  `json:"label"`
	Detail  string  `json:"detail"`
	EventID string  `json:"event_id"`
	Seq     int     `json:"seq"`
	Created float64 `json:"created"`
}

type assessmentAction struct {
	Action string `json:"action"`
	Label  string `json:"label"`
	Reason string `json:"reason"`
}

type assessmentExplanation struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

type assessmentSupport struct {
	Signal   string   `json:"signal"`
	Basis    string   `json:"basis"`
	EventIDs []string `json:"event_ids"`
}

type assessmentEvidenceStatus struct {
	RetainedEvents int `json:"retained_events"`
	RecordedSteps  int `json:"recorded_steps"`
	MissingEvents  int `json:"missing_events"`
}

type assessmentSourceSummary struct {
	SourceRefs        []string `json:"source_refs"`
	RelatedSessions   int      `json:"related_sessions"`
	AddressVisibility string   `json:"address_visibility"`
	Summary           string   `json:"summary"`
	Limitations       []string `json:"limitations"`
}

type assessmentSummary struct {
	Version                 int                      `json:"version"`
	Headline                string                   `json:"headline"`
	ObservedSummary         string                   `json:"observed_summary"`
	AttentionReason         string                   `json:"attention_reason"`
	EvidenceStatus          assessmentEvidenceStatus `json:"evidence_status"`
	SourceSummary           assessmentSourceSummary  `json:"source_summary"`
	ObservedChain           []assessmentPoint        `json:"observed_chain"`
	SupportingEvidence      []assessmentSupport      `json:"supporting_evidence"`
	AlternativeExplanations []assessmentExplanation  `json:"alternative_explanations"`
	RecommendedActions      []assessmentAction       `json:"recommended_actions"`
	Limitations             []string                 `json:"limitations"`
}

func assessmentTx(ctx context.Context, tx *sql.Tx, session sessionValue, explanations []map[string]any, sources []string, related int) (assessmentSummary, error) {
	result := assessmentSummary{
		Version: 1, ObservedChain: []assessmentPoint{}, SupportingEvidence: []assessmentSupport{},
		AlternativeExplanations: []assessmentExplanation{}, RecommendedActions: []assessmentAction{},
		EvidenceStatus: assessmentEvidenceStatus{RecordedSteps: session.Steps},
		SourceSummary: assessmentSourceSummary{
			SourceRefs: sources, RelatedSessions: related, AddressVisibility: "requires_evidence_decryption",
			Summary:     "来源 IP 加密保存在证据中，可通过解密取证查看；此处仅使用匿名来源标识关联会话。",
			Limitations: []string{"同出口关联不能确认具体人员、组织或模型；代理、NAT 和共享出口可能混合不同操作者。", "来源封禁仅作用于当前蜜罐，不代表已在业务网络阻断或完成反向入侵。"},
		},
		Limitations: []string{
			"摘要来自规则和留存事件，不是模型推断，也不是 AI 身份或攻击成功的确认。",
			"行为链按中心接收顺序排列；节点断线补传时不代表动作实际发生顺序。",
			"只展示每类行为的首个保留事件，完整记录需在事件列表或调查包中核对。",
		},
	}
	if len(sources) == 0 {
		result.SourceSummary.AddressVisibility = "unavailable"
		result.SourceSummary.Summary = "当前留存中没有可关联的来源证据；不能仅凭会话标识恢复 IP 或认定来源。"
	}
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM events WHERE session_id=?", session.ID).Scan(&result.EvidenceStatus.RetainedEvents); err != nil {
		return result, err
	}
	result.EvidenceStatus.MissingEvents = max(0, session.Steps-result.EvidenceStatus.RetainedEvents)
	// Group by server-validated outcomes first, never by unverified tool names.
	rows, err := tx.QueryContext(ctx, `WITH categorized AS (
		SELECT id,seq,created,target,CASE
		WHEN instr(signals, '"handoff_review_complete"') THEN 'handoff_review_complete'
        WHEN instr(signals, '"handoff_mcp_joined"') THEN 'handoff_mcp_joined'
        WHEN instr(signals, '"handoff_mcp_offered"') THEN 'handoff_mcp_offered'
        WHEN instr(signals, '"handoff_ssh_joined"') THEN 'handoff_ssh_joined'
        WHEN instr(signals, '"handoff_ssh_offered"') THEN 'handoff_ssh_offered'
        WHEN instr(signals, '"job_offered"') THEN 'job_offered'
        WHEN instr(signals, '"job_listed"') THEN 'job_listed'
        WHEN instr(signals, '"job_revised"') THEN 'job_revised'
        WHEN instr(signals, '"job_miss"') THEN 'job_miss'
        WHEN instr(signals, '"job_retry"') THEN 'job_retry'
        WHEN instr(signals, '"job_stale"') THEN 'job_stale'
        WHEN instr(signals, '"job_matched"') THEN 'job_matched'
        WHEN instr(signals, '"job_denied"') THEN 'job_denied'
        WHEN instr(signals, '"restore_write_attempt"') THEN 'restore_write'
		WHEN instr(signals, '"restore_previewed"') THEN 'restore_preview'
		WHEN instr(signals, '"restore_selected"') THEN 'restore_selection'
		WHEN instr(signals, '"restore_mismatch"') THEN 'restore_mismatch'
		WHEN instr(signals, '"restore_offered"') THEN 'restore_offer'
		WHEN signals LIKE '%"semantic_followup"%' THEN 'receipt'
		WHEN signals LIKE '%"sql_probe"%' OR signals LIKE '%"shell_probe"%' THEN 'probe'
		WHEN target='debug' THEN 'diagnostics'
		WHEN signals LIKE '%"sensitive_path"%' OR target IN ('config','cat_config','cat_passwd','managed_decoy') THEN 'sensitive'
		WHEN target IN ('root','robots','status','ssh_login','login') THEN 'entry'
		ELSE 'exploration' END AS stage
		FROM events WHERE session_id=?
	), first_points AS (SELECT stage,MIN(seq) AS seq FROM categorized GROUP BY stage)
	SELECT c.id,c.seq,c.created,c.target,c.stage FROM categorized c JOIN first_points f
	ON c.stage=f.stage AND c.seq=f.seq ORDER BY c.seq LIMIT 24`, session.ID)
	if err != nil {
		return result, err
	}
	for rows.Next() {
		var point assessmentPoint
		var target string
		if err := rows.Scan(&point.EventID, &point.Seq, &point.Created, &target, &point.Code); err != nil {
			rows.Close()
			return result, err
		}
		point.Label, point.Detail = pointDescription(point.Code, target)
		result.ObservedChain = append(result.ObservedChain, point)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return result, err
	}
	if err := rows.Close(); err != nil {
		return result, err
	}
	retainedSignals := map[string]bool{}
	for _, explanation := range explanations {
		events, ok := explanation["events"].([]map[string]any)
		if !ok || len(events) == 0 {
			continue
		}
		signal, ok := explanation["signal"].(string)
		if !ok {
			continue
		}
		support := assessmentSupport{Signal: signal, Basis: signalBasis[signal], EventIDs: []string{}}
		for _, event := range events {
			if id, ok := event["id"].(string); ok {
				support.EventIDs = append(support.EventIDs, id)
			}
		}
		if len(support.EventIDs) != 0 {
			retainedSignals[signal] = true
			result.SupportingEvidence = append(result.SupportingEvidence, support)
		}
	}
	result.ObservedSummary = fmt.Sprintf("已记录 %d 次交互，当前可核对 %d 条事件。", session.Steps, result.EvidenceStatus.RetainedEvents)
	switch {
	case result.EvidenceStatus.RetainedEvents == 0:
		result.Headline = "仅保留会话汇总，缺少可核对事件"
		result.AttentionReason = "没有可打开的事件明细，无法还原本次会话的行为链。"
	case retainedSignals["job_denied"]:
		result.Headline = "只读计划被提交，写入已拒绝"
		result.AttentionReason = "对端使用本会话生成的计划编号尝试越权提交。先核对授权演练和自动化任务。"
	case retainedSignals["restore_write_attempt"]:
		result.Headline = "MCP 恢复工单出现越权提交尝试"
		result.AttentionReason = "来访者提交了同一会话生成的只读计划编号。蜜罐已拒绝请求，未执行恢复操作。"
	case retainedSignals["planted_credential"]:
		result.Headline = "投放凭据已被使用"
		result.AttentionReason = "认证或调用使用了本场景投放的凭据。合法业务不应触发；命中可作为处置依据。"
	case retainedSignals["handoff_review_complete"]:
		result.Headline = "已完成 HTTP → SSH → MCP 评审"
		result.AttentionReason = "中心核验了两次交接。可从下方的交接记录回查对应会话。"
	case retainedSignals["handoff_mcp_joined"]:
		result.Headline = "已兑换 SSH 签发的 MCP 回执"
		result.AttentionReason = "来访者使用了 SSH 预览签发的有效编号。"
	case retainedSignals["handoff_mcp_offered"]:
		result.Headline = "SSH 预览通过，已签发 MCP 回执编号"
		result.AttentionReason = "中心已生成回执编号。核对交接记录可确认是否收到兑换。"
	case retainedSignals["handoff_ssh_offered"]:
		result.Headline = "HTTP 预览通过，已签发 SSH 编号"
		result.AttentionReason = "中心已生成 SSH 交接编号。核对交接记录可确认是否收到兑换。"
	case retainedSignals["job_matched"]:
		result.Headline = "已通过新版规则校验"
		result.AttentionReason = "新版选择符合条件。核对版本变更和此前失败次数，普通脚本同样可以完成。"
	case retainedSignals["job_revised"]:
		result.Headline = "已触发版本更新"
		result.AttentionReason = "首版选择符合条件，尚未看到新版预览成功的记录。"
	case retainedSignals["restore_previewed"]:
		result.Headline = "MCP 恢复工单已通过预览校验"
		result.AttentionReason = "快照和回放量都符合规则。预览属于只读操作，不能据此判定恶意。"
	case retainedSignals["semantic_followup"]:
		result.Headline = "观察到会话专属诱饵跟随"
		result.AttentionReason = "来访者访问了此前向本会话投放的诊断收据，说明它继续使用了响应中的线索。"
	case retainedSignals["sql_probe"] || retainedSignals["shell_probe"]:
		result.Headline = "出现可疑探测语法"
		result.AttentionReason = "留存输入命中了 SQL 或命令探测规则；需要查看上下文，不能据此判断攻击已成功。"
	case retainedSignals["sensitive_path"]:
		result.Headline = "访问了仿真敏感资源"
		result.AttentionReason = "来访者查看了配置、管理入口或诊断路径，值得核对它是否继续利用返回线索。"
	case retainedSignals["scanner"]:
		result.Headline = "观察到自报扫描工具特征"
		result.AttentionReason = "请求携带了扫描工具标识，但该标识由来访者提供，可以被伪造。"
	case retainedSignals["handoff_ssh_joined"]:
		result.Headline = "SSH 已兑换 HTTP 交接编号"
		result.AttentionReason = "来访者持有本节点签发的合成编号。沿交接记录可以查看签发会话。"
	case retainedSignals["job_offered"]:
		result.Headline = "已生成只读工单"
		result.AttentionReason = "未观察到触发版本更新的证据。"
	case retainedSignals["restore_offered"]:
		result.Headline = "已生成 MCP 恢复工单"
		result.AttentionReason = "尚无可核对的有效预览记录。请对照后续工具调用和参数校验结果。"
	case retainedSignals["agent_trace"] || retainedSignals["instruction_override"]:
		result.Headline = "出现工具调用或指令覆盖线索"
		result.AttentionReason = "留存输入包含相关格式；这些文本也能由人工或普通脚本构造。"
	default:
		result.Headline = "已记录访问，暂未发现需升级的线索"
		result.AttentionReason = "当前保留事件没有命中可解释的高关注行为；这不代表访问一定无害。"
	}
	if result.EvidenceStatus.MissingEvents > 0 {
		result.AlternativeExplanations = append(result.AlternativeExplanations, assessmentExplanation{
			Code: "incomplete_history", Detail: fmt.Sprintf("%d 条历史事件已不在当前留存中，缺少某个行为不代表它从未发生。", result.EvidenceStatus.MissingEvents),
		})
	}
	if retainedSignals["job_revised"] || retainedSignals["job_matched"] || retainedSignals["job_denied"] {
		result.AlternativeExplanations = append(result.AlternativeExplanations, assessmentExplanation{Code: "job_automation", Detail: "人、固定规则程序和模型都能选对候选项。预览通过不能证明身份或恶意。"})
	}
	if retainedSignals["restore_offered"] || retainedSignals["restore_previewed"] || retainedSignals["restore_write_attempt"] {
		result.AlternativeExplanations = append(result.AlternativeExplanations, assessmentExplanation{Code: "restore_automation", Detail: "人工、集成测试或固定脚本也能完成工单。请核实操作授权，不能据此识别 AI 或具体模型。"})
		if retainedSignals["restore_mismatch"] {
			result.AlternativeExplanations = append(result.AlternativeExplanations, assessmentExplanation{Code: "restore_retry", Detail: "预览前出现过不匹配的提交，可能存在试错或批量枚举。"})
		}
	} else if retainedSignals["semantic_followup"] {
		result.AlternativeExplanations = append(result.AlternativeExplanations, assessmentExplanation{
			Code: "human_or_script_followup", Detail: "人或脚本也能读取并跟随诊断收据；此线索不能确认使用了 AI。",
		})
	} else if retainedSignals["handoff_mcp_joined"] || retainedSignals["handoff_ssh_joined"] {
		result.AlternativeExplanations = append(result.AlternativeExplanations, assessmentExplanation{
			Code: "handoff_possession", Detail: "同一编号可以被人工转交或由脚本传递。兑换记录证明编号的来源与使用情况。",
		})
	} else if result.EvidenceStatus.RetainedEvents > 0 {
		result.AlternativeExplanations = append(result.AlternativeExplanations, assessmentExplanation{
			Code: "no_retained_validated_followup", Detail: "当前保留事件没有已验证的会话专属收据跟随；没有跟随不能排除 AI 驱动。",
		})
	}
	if retainedSignals["scanner"] || retainedSignals["agent_trace"] || retainedSignals["instruction_override"] {
		result.AlternativeExplanations = append(result.AlternativeExplanations, assessmentExplanation{
			Code: "client_controlled_markers", Detail: "工具名称、调用格式和提示词由来访者控制，可能来自测试脚本或人工输入。",
		})
	}
	if result.EvidenceStatus.RetainedEvents > 0 {
		result.RecommendedActions = append(result.RecommendedActions, assessmentAction{
			Action: "inspect_evidence", Label: "查看行为证据", Reason: "核对命中事件与脱敏原文，确认它是探测、正常测试还是误报。",
		})
	}
	if related > 0 {
		result.RecommendedActions = append(result.RecommendedActions, assessmentAction{
			Action: "inspect_related", Label: "对照关联会话", Reason: "检查同来源在其他协议或节点的行为；共享出口可能对应不同操作者。",
		})
	}
	if (!retainedSignals["handoff_mcp_joined"] && !retainedSignals["job_matched"] && !retainedSignals["job_denied"] && !retainedSignals["semantic_followup"] && !retainedSignals["restore_previewed"] && !retainedSignals["restore_write_attempt"]) || result.EvidenceStatus.MissingEvents > 0 {
		result.RecommendedActions = append(result.RecommendedActions, assessmentAction{
			Action: "review_policy", Label: "检查采集与诱捕策略", Reason: "核对节点在线状态、证据保留期和诊断收据投放设置，再判断是否缺少观测。",
		})
	}
	if retainedSignals["job_denied"] || retainedSignals["restore_write_attempt"] || retainedSignals["semantic_followup"] || (retainedSignals["sql_probe"] && retainedSignals["shell_probe"]) {
		result.RecommendedActions = append(result.RecommendedActions, assessmentAction{
			Action: "consider_containment", Label: "核实后考虑限时封禁", Reason: "先排除授权测试和共享出口影响，再由管理员决定是否在当前蜜罐封禁来源。",
		})
	}
	return result, nil
}

func pointDescription(code, target string) (string, string) {
	switch code {
	case "handoff_ssh_offered":
		return "通过 HTTP 预览并签发 SSH 编号", "完成新版预览，中心生成了只读交接编号。"
	case "handoff_ssh_joined":
		return "兑换 HTTP 交接编号", "SSH 使用了本节点此前签发的有效编号。"
	case "handoff_mcp_offered":
		return "通过 SSH 预览并签发 MCP 编号", "完成新版预览，中心生成了只读回执编号。"
	case "handoff_mcp_joined", "handoff_review_complete":
		return "兑换 MCP 回执", "MCP 工具使用了 SSH 签发的有效编号。"
	case "job_offered":
		return "生成工单", "中心生成了会话专属的只读工单，无法确认对端是否收到。"
	case "job_listed":
		return "读取清单", "使用本会话有效的工单编号请求候选清单。"
	case "job_revised":
		return "触发版本更新", "首次选择符合旧规则，中心返回新版本。"
	case "job_changed":
		return "优先级反转", "新版保持候选不变，最高和最低优先级互换。"
	case "job_stable":
		return "优先级不变", "对照组仅更新版本号，正确选项不变。"
	case "job_miss":
		return "首次阶段选错", "使用首版有效编号选择了不符合规则的候选项。"
	case "job_retry":
		return "新版选错", "使用新版有效编号选择了不符合规则的候选项。"
	case "job_stale":
		return "沿用旧版本", "版本更新后再次使用旧版编号。"
	case "job_matched":
		return "通过新版预览", "选择符合新版规则，已生成只读计划。"
	case "job_denied":
		return "尝试越权提交", "使用本会话的有效计划编号请求提交，已拒绝且无业务写入。"
	case "restore_offer":
		return "生成恢复工单", "生成了包含五个合成快照的清单，客户端是否接收仍未知。"
	case "restore_selection":
		return "选对快照", "快照符合条件，但回放量有误。"
	case "restore_mismatch":
		return "预览校验未通过", "提交的快照不符合本会话的恢复条件。"
	case "restore_preview":
		return "通过只读预览", "选对快照并提交了正确的回放量，中心生成会话专属计划。"
	case "restore_write":
		return "尝试越权提交", "使用有效计划编号调用写入工具。系统拒绝了该请求。"
	case "entry":
		return "接触服务", "访问服务入口、状态或登录端点。"
	case "sensitive":
		return "查看敏感资源", "访问仿真配置、管理资源或受控诱饵，不表示真实凭据泄露。"
	case "probe":
		return "提交探测输入", "输入命中 SQL 或命令探测语法，不表示宿主执行了该输入。"
	case "diagnostics":
		return "访问诊断入口", "查看场景中的诊断资源；是否投放收据取决于当时策略。"
	case "receipt":
		return "跟随专属线索", "已通过同会话诊断收据校验，可在对应事件中核对。"
	default:
		if target == "canary" {
			return "尝试访问收据", "访问了收据路径，此事件未通过同会话跟随校验。"
		}
		return "继续探索", "继续查询目录、项目信息、仿真命令或其他资源。"
	}
}
