package app

import (
	"fmt"
	"strings"

	"github.com/Coff0xc/sahara/internal/casework"
)

func (o caseCompareOptions) choose(zh, en string) string {
	if o.language == "en" {
		return en
	}
	return zh
}

var caseComparisonLabels = map[string][2]string{
	"all_facts":              {"全部可见事实（去重）", "Distinct visible facts"},
	"identical":              {"两份签名快照相同", "Identical signed snapshots"},
	"same_revision":          {"同一修订，快照不同", "Different snapshots at the same revision"},
	"review_extension":       {"右份延续了左份的复核历史", "Right extends the review history"},
	"incomparable":           {"两份导出不可对照", "Exports cannot be compared"},
	"different_case":         {"案件编号不同。请核对两份材料的来源。", "Different case references. Check both sources."},
	"different_anchor":       {"案件锚点不同。请核对原始导出。", "Different anchors. Check the original exports."},
	"different_creation":     {"案件创建记录不同。请核对归档或恢复来源。", "Different creation records. Check archive or restore provenance."},
	"divergent_reviews":      {"复核历史出现分叉。请向授权保管人核对审计记录。", "Review histories diverge. Check the audit trail with the authorized custodian."},
	"reverse_revision":       {"右份修订号更小。核对顺序后可将较早修订放在左侧。", "Right has a lower revision. Confirm the order and put the earlier revision on the left."},
	"unsupported_gap":        {"存在未知、重复或结构不受支持的缺口。请核对版本。", "Unrecognized, duplicate or unsupported gap. Check the exporter version."},
	"ambiguous_scope":        {"锚点、复核或交接的证据范围不能确认。请核对原始导出。", "Ambiguous anchor, review or handoff scope. Check the original exports."},
	"event_identity_changed": {"同编号事件的会话、序号或接收时间不一致。请核对归档来源。", "A shared event has conflicting session, sequence or receipt time. Check provenance."},
	"business_scope_changed": {"同编号事件的业务归属不一致。请核对场景及部署来源。", "A shared event has different business scopes. Check deployment provenance."},

	"primary": {"主事实", "Primary facts"}, "reviewed": {"人工关联事实", "Reviewed facts"}, "absent": {"未收录", "Not included"},
	"active_associations": {"有效关联记录", "Active associations"}, "handoffs": {"已核验交接", "Verified handoffs"},
	"business_evidence": {"业务证明", "Business evidence"}, "checkpoints": {"业务检查点", "Business checkpoints"},
	"support": {"规则支持事件", "Rule support"}, "counterexamples": {"规则反例", "Counterexamples"}, "counter": {"规则反例", "Counterexample"},
	"matched": {"匹配", "Matched"}, "not_matched": {"未匹配", "No match"}, "insufficient_evidence": {"证据不足", "Insufficient evidence"},
	"anchor_missing": {"未收录锚点", "Anchor missing"}, "retained_session_missing": {"缺少留存会话", "Retained session missing"},
	"sequence_missing": {"会话序列缺口", "Session sequence gap"}, "event_limit": {"事件数量上限", "Event limit"}, "graph_limit": {"关联图上限", "Graph limit"},
	"handoff_origin_missing": {"缺少交接起点", "Handoff origin missing"}, "handoff_destination_missing": {"缺少交接终点", "Handoff destination missing"},
	"handoff_inconsistent": {"交接不一致", "Inconsistent handoff"}, "permission_decision_missing": {"权限判定缺失", "Permission decision missing"},
	"sealed_excerpt_unavailable": {"封存片段不可用", "Sealed excerpt unavailable"}, "review_evidence_unavailable": {"复核证据不可用", "Review evidence unavailable"},
	"associate": {"登记人工关联", "Association recorded"}, "withdraw": {"撤回人工关联", "Association withdrawn"},
	"revoke_decoy": {"记录本地蜜标撤销", "Local decoy revocation recorded"},
	"left":         {"仅左份", "Left only"}, "right": {"仅右份", "Right only"},
	"only_left": {"仅左份收录", "Included on left only"}, "only_right": {"仅右份收录", "Included on right only"},
	"scope_changed": {"事实分组变化", "Scope changed"}, "review_reference_only": {"仅有复核引用", "Review reference only"},
	"protocol": {"协议不同", "Protocol differs"}, "action": {"动作不同", "Action differs"}, "stages": {"阶段不同", "Stages differ"},
	"permission_risk": {"权限风险不同", "Permission risk differs"}, "scenario_version": {"场景版本不同", "Scenario version differs"},
	"risk_rule_version": {"风险规则版本不同", "Risk rule version differs"}, "decision": {"判定不同", "Decision differs"},
	"failure": {"失败分类不同", "Failure category differs"}, "business_changed": {"业务证明内容不同", "Business evidence differs"},
	"checkpoint": {"业务检查点", "Business checkpoint"}, "checkpoint_changed": {"检查点绑定不同", "Checkpoint binding differs"},
}

func (o caseCompareOptions) labelCase(code string) string {
	if words, ok := caseComparisonLabels[code]; ok {
		return o.choose(words[0], words[1])
	}
	// The field list also uses fixed left/right variants of the gap and
	// evidence labels. Never fall back to displaying an unknown input.
	for _, side := range []string{"left", "right"} {
		if kind, ok := strings.CutSuffix(code, "_"+side); ok {
			if words, ok := caseComparisonLabels[kind]; ok {
				return o.choose(words[0], words[1]) + " · " + o.labelCase(side)
			}
		}
	}
	return o.choose("待复核", "Check source")
}

func (o caseCompareOptions) explain(relation string) string {
	switch relation {
	case "identical":
		return o.choose("比较的是签名快照。两份可能同时存在缺口，仍需核对独立归档。", "Both signed snapshots may share gaps. Check independent records for completeness.")
	case "same_revision":
		return o.choose("修订号跟随人工复核。留存、导出上限或证据投影可能不同。无法从本次对照确定先后。", "Revision follows human reviews. Retention, view limits or evidence fields can differ. Export order is unknown.")
	case "review_extension":
		return o.choose("左份的全部复核记录按原顺序出现在右份开头。右份另有复核记录。请分别查看证据变化。", "Every earlier review forms an exact prefix on the right. Check the additional reviews separately from changes in evidence.")
	}
	return o.choose("已停止对照，未合并两份内容。", "Comparison stopped. The contents were kept separate.")
}

func (o caseCompareOptions) summary(r casework.Comparison) string {
	var out strings.Builder
	fmt.Fprintln(&out, o.choose("两份导出均已验签", "Both signatures verified"), " · ", o.labelCase(r.Relation))
	fmt.Fprintln(&out, o.explain(r.Relation))
	if !r.Comparable {
		fmt.Fprintln(&out, o.labelCase(r.Reason))
		return out.String()
	}
	d := r.Details
	fmt.Fprintf(&out, o.choose("左份修订 %d  右份修订 %d  追加复核 %d  缺口 %d / %d\n", "Revision %d / %d  Additional reviews %d  Gaps %d / %d\n"),
		d.Left.Revision, d.Right.Revision, len(d.Reviews), d.Left.GapCount, d.Right.GapCount)
	fmt.Fprintln(&out, o.choose("影子规则（左 / 右）", "Shadow rule (left / right)"), o.labelCase(d.Left.RuleResult), "/", o.labelCase(d.Right.RuleResult))
	for _, list := range [][]casework.SetCoverage{d.Sets, d.Gaps} {
		for _, s := range list {
			fmt.Fprintf(&out, o.choose("  %s  两份都有 %d  仅左份 %d  仅右份 %d\n", "  %s  Both %d  Left only %d  Right only %d\n"), o.labelCase(s.Category), s.Both, s.LeftOnly, s.RightOnly)
		}
	}
	for _, item := range d.Reviews {
		fmt.Fprintf(&out, "  R%d  E%d  %s", item.Revision, item.Event, o.labelCase(item.Action))
		if item.WithdrawnRevision != 0 {
			fmt.Fprintf(&out, "  → R%d", item.WithdrawnRevision)
		}
		fmt.Fprintln(&out)
	}
	fmt.Fprintln(&out, o.choose("单侧缺失不能证明删除。请复核来源授权和留存范围。用 --html 查看逐项位置。", "Absence does not prove deletion. Check authorization and retention. Use --html for item positions."))
	return out.String()
}
