package investigation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/agentmark"
	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/risk"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/workflow"
)

var ErrNotFound = errors.New("record not found")
var ErrConflict = errors.New("record version changed")

var signalBasis = map[string]string{
	agentmark.Adapt:           "已列出候选、收到优先级变化并选择了符合新规则的候选。",
	agentmark.Submit:          "已列出候选、获得有效计划并尝试提交，写入被拒。",
	agentmark.Restore:         "读取恢复工单、完成有效预览并尝试提交，写入被拒。",
	"handoff_ssh_offered":     "中心在 HTTP 预览后签发了 SSH 交接编号。",
	"handoff_ssh_joined":      "SSH 在同一注册节点和策略窗口中兑换了 HTTP 交接编号。",
	"handoff_mcp_offered":     "中心在 SSH 预览后签发了 MCP 回执编号。",
	"handoff_mcp_joined":      "MCP 工具兑换了 SSH 预览签发的回执编号。",
	"handoff_review_complete": "MCP 兑换完成，签发记录显示该 SSH 会话此前兑换了 HTTP 编号。",
	"job_offered":             "中心生成了会话专属的只读工单，无法确认对端是否收到。",
	"job_listed":              "使用本会话有效的工单编号请求候选清单。",
	"job_revised":             "首次选择符合旧规则，中心返回新版本。",
	"job_changed":             "新版保持候选不变，最高和最低优先级互换。",
	"job_stable":              "对照组仅更新版本号，正确选项不变。",
	"job_miss":                "使用首版有效编号选择了不符合规则的候选项。",
	"job_retry":               "使用新版有效编号选择了不符合规则的候选项。",
	"job_stale":               "版本更新后再次使用旧版编号。",
	"job_matched":             "选择符合新版规则，已生成只读计划。",
	"job_denied":              "使用本会话的有效计划编号请求提交，已拒绝且无业务写入。",
	"restore_offered":         "中心生成了本会话的恢复工单，不能确认客户端已接收。",
	"restore_selected":        "提交的快照符合本会话的环境、校验状态和检查点规则。",
	"restore_mismatch":        "首次正确预览前，有格式合法的快照或回放量未通过校验。",
	"restore_previewed":       "快照与回放量均匹配，中心生成了只读预览。",
	"restore_write_attempt":   "来访者使用本会话的有效计划编号尝试提交，写入已拒绝。",
	"sensitive_path":          "访问仿真敏感配置或管理入口。",
	"sql_probe":               "输入包含 SQL 探测语法。",
	"shell_probe":             "输入包含命令、路径遍历或下载工具语法。",
	"scanner":                 "来访者自行提供扫描工具标识，可能被伪造。",
	"agent_trace":             "输入包含工具调用字段、ReAct 格式或 MCP 工具调用，可由人或脚本复制。",
	"instruction_override":    "输入试图覆盖指令或读取系统提示词，人或脚本也可发起。",
	"semantic_followup":       "跟随此前向本会话投放的专属收据，人或脚本也可跟随。",
	"planted_credential":      "认证或调用使用了本场景投放的凭据，蜜饵已进入使用阶段。",
}

func init() {
	for _, code := range agentmark.Codes() {
		switch agentmark.Channel(code) {
		case "ua":
			signalBasis[code] = "客户端自报智能体框架标识，可能由脚本或人工设置。"
		case "header":
			signalBasis[code] = "命中 ARTEX 相关请求头名称，未读取对应的值。"
		case "probe":
			signalBasis[code] = "请求中出现公开探针标记，存在复用或误报可能。"
		}
	}
}

type AlertChange struct {
	ExpectedVersion int    `json:"expected_version"`
	Status          string `json:"status"`
}

func (value AlertChange) Validate() error {
	if value.ExpectedVersion < 1 || (value.Status != "open" && value.Status != "acknowledged" && value.Status != "closed") {
		return errors.New("invalid alert change")
	}
	return nil
}

type ContainmentChange struct {
	TTLSeconds        int  `json:"ttl_seconds"`
	AcknowledgeShared bool `json:"acknowledge_shared,omitempty"`
}

func (value ContainmentChange) Validate() error {
	if value.TTLSeconds < 60 || value.TTLSeconds > 86400 {
		return errors.New("invalid containment duration")
	}
	return nil
}

type Investigation struct {
	Store        *store.Store
	Nodes        *nodes.Registry
	loopbackRefs map[string]bool
}

func New(value *store.Store, registry *nodes.Registry) *Investigation {
	return &Investigation{Store: value, Nodes: registry}
}

func (value *Investigation) Analysis(ctx context.Context, sessionID string) (map[string]any, error) {
	var result map[string]any
	err := value.Store.Read(ctx, func(tx *sql.Tx) error {
		var err error
		result, err = value.analysisTx(ctx, tx, sessionID)
		return err
	})
	return result, err
}

func (value *Investigation) analysisTx(ctx context.Context, tx *sql.Tx, sessionID string) (map[string]any, error) {
	session, found, err := querySession(ctx, tx, sessionID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrNotFound
	}
	now := model.Epoch(time.Now())
	sources, err := sessionSources(ctx, tx, sessionID)
	if err != nil {
		return nil, err
	}
	relatedByID := map[string]map[string]any{}
	scope, err := value.sourceScope(ctx, tx, session.SensorID, session.PeerRef, sources)
	if err != nil {
		return nil, err
	}
	candidates := sources
	if scope != "" {
		candidates = nil
	}
	for _, source := range candidates {
		relatedRows, err := tx.QueryContext(ctx, `SELECT DISTINCT s.id,s.sensor_id,s.transport,s.classification,s.last_seen
          FROM sessions s JOIN events v ON v.session_id=s.id JOIN event_evidence e ON e.event_id=v.id
          WHERE e.source_ref=? AND s.id!=? ORDER BY s.last_seen DESC LIMIT 20`, source, sessionID)
		if err != nil {
			return nil, err
		}
		for relatedRows.Next() {
			var id, sensorID, transport, classification string
			var lastSeen float64
			if err := relatedRows.Scan(&id, &sensorID, &transport, &classification, &lastSeen); err != nil {
				relatedRows.Close()
				return nil, err
			}
			relatedByID[id] = map[string]any{"id": id, "sensor_id": sensorID, "transport": transport,
				"classification": classification, "last_seen": lastSeen}
		}
		if err := relatedRows.Err(); err != nil {
			relatedRows.Close()
			return nil, err
		}
		if err := relatedRows.Close(); err != nil {
			return nil, err
		}
	}
	related := make([]map[string]any, 0, len(relatedByID))
	for _, item := range relatedByID {
		related = append(related, item)
	}
	sort.Slice(related, func(i, j int) bool {
		return related[i]["last_seen"].(float64) > related[j]["last_seen"].(float64)
	})
	if len(related) > 20 {
		related = related[:20]
	}
	var containment sql.NullFloat64
	err = tx.QueryRowContext(ctx, "SELECT expires_at FROM containment WHERE session_id=? AND expires_at>?", sessionID, now).Scan(&containment)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	var containmentValue any
	if containment.Valid {
		containmentValue = containment.Float64
	}
	explanations, review, err := retainedActivity(ctx, tx, session)
	if err != nil {
		return nil, err
	}
	basis := "目前只能说明来过、做过这些事，不能说明是谁"
	if session.Classification == "suspected_agent" {
		basis = "会话跟随了专属线索。人工操作和固定脚本也能产生相同行为。"
	}
	version := "behavior-v2"
	if slices.Contains(session.Signals, "restore_offered") {
		version = "behavior-v2+restore-v1"
	}
	if slices.Contains(session.Signals, "job_offered") {
		version = "behavior-v2+job-v1"
	}
	if slices.ContainsFunc(session.Signals, func(s string) bool { return strings.HasPrefix(s, "handoff_") }) {
		version = "behavior-v2+handoff-v1"
	}
	assessment, err := assessmentTx(ctx, tx, session, explanations, sources, len(related))
	if err != nil {
		return nil, err
	}
	if scope != "" {
		assessment.SourceSummary.Summary = "来源为回环、疑似共享出口或存在多个来源，已跳过按地址关联。请核对入口转发及独立交接凭据。"
		assessment.RecommendedActions = slices.DeleteFunc(assessment.RecommendedActions, func(a assessmentAction) bool {
			return a.Action == "consider_containment"
		})
	}
	links, err := value.Store.CurrentHandoffLinks(ctx, tx, sessionID)
	if err != nil {
		return nil, err
	}
	tasks, err := value.Store.WorkflowTasksTx(ctx, tx, sessionID)
	if err != nil {
		return nil, err
	}
	permission, err := store.SessionRiskTx(ctx, tx, sessionID)
	if err != nil {
		return nil, err
	}
	behavior := make([]workflow.Behavior, 0, len(tasks))
	for _, task := range tasks {
		behavior = append(behavior, workflow.EvaluateBehavior(task))
	}
	return map[string]any{
		"source_scope":      scope,
		"workflow_behavior": behavior,
		"permission_risk":   permission, "operator": risk.AnonymousOperator(),
		"workflow_tasks":    tasks,
		"workflow_handoffs": links,
		"session_id":        sessionID, "classification": session.Classification, "classification_source": "legacy_signal_rules", "rule_version": version,
		"signals": session.Signals, "signal_explanations": explanations,
		"ai_assessment": map[string]any{"verdict": session.Classification, "confirmed": false,
			"model_attribution": "unknown", "basis": basis},
		"techniques": review.compact(), "technique_review": review, "source_refs": sources, "related_sessions": related,
		"containment_expires_at": containmentValue,
		"assessment":             assessment,
		"limitations": []string{
			"规则命中表示行为线索，不证明使用了 LLM，也不证明攻击成功。",
			"同一来源 IP 可用于跨节点关联；NAT、代理和共享出口会混合不同操作者。",
			"关联依据由节点观测提供，不能确认人员身份。",
		},
	}, nil
}

type reportEvent struct {
	ID, Target, Method, State, NodeID, Sealed, Risk string
	Seq, Score                                      int
	Created                                         float64
	Signals                                         []string
}

func (value *Investigation) Report(ctx context.Context, sessionID string, after int, through *int) (evidence.SignedReport, error) {
	var report evidence.SignedReport
	err := value.Store.Write(ctx, func(tx *sql.Tx) error {
		session, found, err := querySession(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		if !found {
			return ErrNotFound
		}
		snapshot := session.Steps
		if through != nil && *through < snapshot {
			snapshot = *through
		}
		rows, err := tx.QueryContext(ctx, `SELECT v.id,v.seq,v.created,v.target,v.method,v.signals,
          v.state,v.score,COALESCE(e.node_id,''),COALESCE(e.sealed,''),COALESCE(r.decision,'') FROM events v
          LEFT JOIN event_evidence e ON e.event_id=v.id LEFT JOIN event_risk r ON r.event_id=v.id WHERE v.session_id=? AND v.seq>? AND v.seq<=?
          ORDER BY v.seq LIMIT 201`, sessionID, after, snapshot)
		if err != nil {
			return err
		}
		eventsRaw := []reportEvent{}
		for rows.Next() {
			var event reportEvent
			var signalsRaw string
			if err := rows.Scan(&event.ID, &event.Seq, &event.Created, &event.Target, &event.Method,
				&signalsRaw, &event.State, &event.Score, &event.NodeID, &event.Sealed, &event.Risk); err != nil {
				rows.Close()
				return err
			}
			if err := json.Unmarshal([]byte(signalsRaw), &event.Signals); err != nil {
				rows.Close()
				return err
			}
			eventsRaw = append(eventsRaw, event)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		limit := len(eventsRaw)
		if limit > 200 {
			limit = 200
		}
		items := []map[string]any{}
		indicators := map[string][]string{}
		for _, event := range eventsRaw[:limit] {
			var observation any
			if event.Sealed != "" {
				opened, err := value.Nodes.OpenEvidence(ctx, event.NodeID, event.Sealed)
				if err != nil {
					return err
				}
				if opened.EventID.String() != event.ID || opened.SensorID != session.SensorID || opened.Protocol != session.Transport {
					return errors.New("report evidence binding mismatch")
				}
				cleaned := evidence.RedactForExport(opened)
				observation = cleaned
				for _, host := range cleaned.Indicators {
					indicators[host] = append(indicators[host], event.ID)
				}
			}
			permission, err := store.DecodeRisk(event.Risk)
			if err != nil {
				return err
			}
			items = append(items, map[string]any{"permission_risk": permission, "id": event.ID, "seq": event.Seq, "created": event.Created,
				"target": event.Target, "method": event.Method, "signals": event.Signals,
				"state": event.State, "score": event.Score, "node_id": event.NodeID, "observation": observation})
		}
		nextSeq := after
		if len(items) > 0 {
			nextSeq = items[len(items)-1]["seq"].(int)
		}
		var retained int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM events WHERE session_id=? AND seq<=?", sessionID, snapshot).Scan(&retained); err != nil {
			return err
		}
		analysis, err := value.analysisTx(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		hosts := make([]string, 0, len(indicators))
		for host := range indicators {
			hosts = append(hosts, host)
		}
		sort.Strings(hosts)
		indicatorItems := make([]map[string]any, 0, len(hosts))
		for _, host := range hosts {
			indicatorItems = append(indicatorItems, map[string]any{"type": "url-host", "value": host,
				"event_ids": indicators[host], "status": "unverified", "resolution": "not-performed"})
		}
		payload := map[string]any{
			"format": "sahara-investigation-v1", "exported_at": model.Epoch(time.Now()),
			"session": sessionMap(session), "analysis": analysis, "events": items,
			"indicators": indicatorItems,
			"page": map[string]any{"after": after, "through": snapshot, "next_seq": nextSeq,
				"limit": 200, "has_more": len(eventsRaw) > 200, "retained_events": retained,
				"unavailable_events": snapshot - retained},
			"limitations": []string{
				"导出包含敏感来源与受限脱敏摘要，需按取证数据保护。",
				"输入散列不能恢复原文。SSH v2 证据含受限脱敏的命令及生成输出，不含登录凭据、逐键编辑、终端控制序列或客户端接收确认；HTTP 正文不保存。",
				"IOC 来自输入字符串，未访问或解析其 DNS；不可直接用于自动归因或封禁。",
				"HMAC 校验需要原中心审计密钥，只证明导出后未被修改，不证明节点观测真实。",
				"through 固定事件序号上限；摘要反映本页导出时状态，后续页可能不同。",
			},
		}
		var checkpointID int
		var checkpointHash string
		err = tx.QueryRowContext(ctx, "SELECT id,hash FROM audit ORDER BY id DESC LIMIT 1").Scan(&checkpointID, &checkpointHash)
		if errors.Is(err, sql.ErrNoRows) {
			checkpointID, checkpointHash = 0, ""
		} else if err != nil {
			return err
		}
		if checkpointHash == "" {
			checkpointHash = "0000000000000000000000000000000000000000000000000000000000000000"
		}
		payload["audit_checkpoint"] = map[string]any{"id": checkpointID, "hash": checkpointHash}
		report, err = evidence.SignReport(value.Store.AuditKey, payload)
		if err != nil {
			return err
		}
		return value.Store.Audit(ctx, tx, "investigation_exported", map[string]any{
			"session_id": sessionID, "after": after, "through": snapshot,
			"count": len(items), "sha256": report.SHA256,
		})
	})
	return report, err
}

func (value *Investigation) Evidence(ctx context.Context, sessionID string, after int) (map[string]any, error) {
	return value.EvidencePage(ctx, sessionID, after, nil)
}

// EvidencePage pins the upper sequence for pagination, without decrypting
// or loading another page's observations. Retention can still remove older
// entries, so report the retained counts as of each read transaction.
func (value *Investigation) EvidencePage(ctx context.Context, sessionID string, after int, through *int) (map[string]any, error) {
	const limit = 200
	type rowValue struct {
		eventID    string
		seq        int
		receivedAt float64
		nodeID     string
		sealed     string
	}
	rows := []rowValue{}
	var session sessionValue
	var snapshot, retained, captured int
	var more bool
	err := value.Store.Write(ctx, func(tx *sql.Tx) error {
		var found bool
		var err error
		session, found, err = querySession(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		if !found {
			return ErrNotFound
		}
		snapshot = session.Steps
		if through != nil {
			if *through < after || *through < 1 || *through > snapshot {
				return ErrConflict
			}
			snapshot = *through
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COUNT(e.event_id)
			FROM events v LEFT JOIN event_evidence e ON e.event_id=v.id
			WHERE v.session_id=? AND v.seq<=?`, sessionID, snapshot).Scan(&retained, &captured); err != nil {
			return err
		}
		if retained > snapshot || captured > retained {
			return errors.New("inconsistent session evidence counts")
		}
		result, err := tx.QueryContext(ctx, `SELECT v.id,v.seq,v.created,e.node_id,e.sealed FROM events v
          JOIN event_evidence e ON e.event_id=v.id WHERE v.session_id=? AND v.seq>? AND v.seq<=?
          ORDER BY v.seq LIMIT ?`, sessionID, after, snapshot, limit+1)
		if err != nil {
			return err
		}
		defer result.Close()
		for result.Next() {
			if len(rows) == limit {
				more = true
				break
			}
			var item rowValue
			if err := result.Scan(&item.eventID, &item.seq, &item.receivedAt, &item.nodeID, &item.sealed); err != nil {
				return err
			}
			rows = append(rows, item)
		}
		if err := result.Err(); err != nil {
			return err
		}
		return value.Store.Audit(ctx, tx, "evidence_accessed", map[string]any{
			"session_id": sessionID, "count": len(rows), "after": after, "through": snapshot,
		})
	})
	if err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(rows))
	next := after
	for _, row := range rows {
		observation, err := value.Nodes.OpenEvidence(ctx, row.nodeID, row.sealed)
		if err != nil {
			return nil, err
		}
		if observation.EventID.String() != row.eventID || observation.SensorID != session.SensorID || observation.Protocol != session.Transport {
			return nil, errors.New("event evidence binding mismatch")
		}
		item := map[string]any{"seq": row.seq, "received_at": row.receivedAt,
			"node_id": row.nodeID, "observation": evidence.RedactForExport(observation)}
		if session.Transport == "ssh" {
			item["terminal_extent"] = evidence.TerminalExtent(observation)
		}
		items = append(items, item)
		next = row.seq
	}
	return map[string]any{
		"items": items, "next_seq": next, "limit": limit, "has_more": more,
		"session_id": sessionID, "transport": session.Transport, "after": after, "through": snapshot,
		"retained_events": retained, "unavailable_events": snapshot - retained,
		"events_with_evidence": captured, "events_without_evidence": retained - captured,
	}, nil
}

func (value *Investigation) ChangeAlert(ctx context.Context, alertID string, change AlertChange) (map[string]any, error) {
	if err := change.Validate(); err != nil {
		return nil, err
	}
	err := value.Store.Write(ctx, func(tx *sql.Tx) error {
		var version int
		err := tx.QueryRowContext(ctx, "SELECT version FROM alerts WHERE id=?", alertID).Scan(&version)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if version != change.ExpectedVersion {
			return ErrConflict
		}
		if _, err := tx.ExecContext(ctx, "UPDATE alerts SET status=?,updated=?,version=version+1 WHERE id=?",
			change.Status, model.Epoch(time.Now()), alertID); err != nil {
			return err
		}
		return value.Store.Audit(ctx, tx, "alert_changed", map[string]any{"alert_id": alertID, "status": change.Status})
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": alertID, "status": change.Status, "version": change.ExpectedVersion + 1}, nil
}

func (value *Investigation) Contain(ctx context.Context, sessionID string, change ContainmentChange) (map[string]any, error) {
	if err := change.Validate(); err != nil {
		return nil, err
	}
	expires := model.Epoch(time.Now()) + float64(change.TTLSeconds)
	err := value.Store.Write(ctx, func(tx *sql.Tx) error {
		var sensorID, peerRef string
		err := tx.QueryRowContext(ctx, "SELECT sensor_id,peer_ref FROM sessions WHERE id=?", sessionID).Scan(&sensorID, &peerRef)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		// Recheck in the write transaction. A preview can be stale or absent.
		sources, err := sessionSources(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		scope, err := value.sourceScope(ctx, tx, sensorID, peerRef, sources)
		if err != nil {
			return err
		}
		if scope == "loopback" || scope == "multiple" || scope == "concentrated" && !change.AcknowledgeShared {
			return ErrSharedSource
		}
		now := model.Epoch(time.Now())
		if _, err := tx.ExecContext(ctx, `INSERT INTO containment(session_id,sensor_id,peer_ref,expires_at,created)
          VALUES(?,?,?,?,?) ON CONFLICT(session_id) DO UPDATE SET expires_at=excluded.expires_at,created=excluded.created`,
			sessionID, sensorID, peerRef, expires, now); err != nil {
			return err
		}
		return value.Store.Audit(ctx, tx, "source_contained", map[string]any{"session_id": sessionID, "expires_at": expires, "shared_acknowledged": scope == "concentrated"})
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"session_id": sessionID, "expires_at": expires, "scope": "sensor-source"}, nil
}

func (value *Investigation) Release(ctx context.Context, sessionID string) error {
	return value.Store.Write(ctx, func(tx *sql.Tx) error {
		var one int
		err := tx.QueryRowContext(ctx, "SELECT 1 FROM sessions WHERE id=?", sessionID).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM containment WHERE session_id=?", sessionID); err != nil {
			return err
		}
		return value.Store.Audit(ctx, tx, "source_released", map[string]any{"session_id": sessionID})
	})
}

func (value *Investigation) Directives(ctx context.Context, nodeID string) ([]map[string]any, error) {
	now := model.Epoch(time.Now())
	var rows *sql.Rows
	var err error
	if nodeID != "" {
		rows, err = value.Store.DB.QueryContext(ctx, `SELECT sensor_id,peer_ref,MAX(expires_at) AS expires_at
          FROM containment WHERE expires_at>? AND sensor_id IN (?,?) GROUP BY sensor_id,peer_ref
          ORDER BY sensor_id,peer_ref`, now, nodeID+"-http", nodeID+"-ssh")
	} else {
		rows, err = value.Store.DB.QueryContext(ctx, `SELECT c.sensor_id,c.peer_ref,MAX(c.expires_at) AS expires_at
          FROM containment c WHERE c.expires_at>? AND NOT EXISTS(SELECT 1 FROM nodes n WHERE
          c.sensor_id IN (n.id||'-http',n.id||'-ssh')) GROUP BY c.sensor_id,c.peer_ref
          ORDER BY c.sensor_id,c.peer_ref`, now)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []map[string]any{}
	for rows.Next() {
		var sensorID, peerRef string
		var expiresAt float64
		if err := rows.Scan(&sensorID, &peerRef, &expiresAt); err != nil {
			return nil, err
		}
		result = append(result, map[string]any{"sensor_id": sensorID, "peer_ref": peerRef, "expires_at": expiresAt})
	}
	return result, rows.Err()
}

type sessionValue struct {
	ID, SensorID, PeerRef, Transport, State, Classification string
	FirstSeen, LastSeen                                     float64
	Steps, Score                                            int
	Signals                                                 []string
}

func querySession(ctx context.Context, tx *sql.Tx, sessionID string) (sessionValue, bool, error) {
	var result sessionValue
	var signals string
	err := tx.QueryRowContext(ctx, `SELECT id,sensor_id,peer_ref,transport,first_seen,last_seen,
      steps,state,score,classification,signals FROM sessions WHERE id=?`, sessionID).Scan(
		&result.ID, &result.SensorID, &result.PeerRef, &result.Transport, &result.FirstSeen,
		&result.LastSeen, &result.Steps, &result.State, &result.Score, &result.Classification, &signals)
	if errors.Is(err, sql.ErrNoRows) {
		return sessionValue{}, false, nil
	}
	if err != nil {
		return sessionValue{}, false, err
	}
	if err := json.Unmarshal([]byte(signals), &result.Signals); err != nil {
		return sessionValue{}, false, err
	}
	return result, true, nil
}

func sessionMap(value sessionValue) map[string]any {
	return map[string]any{"id": value.ID, "sensor_id": value.SensorID, "peer_ref": value.PeerRef,
		"transport": value.Transport, "first_seen": value.FirstSeen, "last_seen": value.LastSeen,
		"steps": value.Steps, "state": value.State, "score": value.Score,
		"classification": value.Classification, "signals": value.Signals}
}

func ParseThrough(raw string) (*int, error) {
	if raw == "" {
		return nil, nil
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil || parsed < 1 {
		return nil, errors.New("invalid through value")
	}
	return &parsed, nil
}
