package bizsim

import "strconv"

// An intake hold must be resolved against its actual cause. An invalid
// source cannot be repaired in place and must be withdrawn.
type intakeRules struct {
	reconcile, correction string
	missing, supplement   string
	invalid               string
}

var intakeByGroup = map[string]intakeRules{
	"manufacturing": {"批量不符", "按批次重盘", "批次凭单缺失", "补齐批次凭单", "批次已报废"},
	"logistics":     {"交接数不符", "双向清点交接数", "交接清单缺失", "补签交接清单", "货物已拒收"},
	"hospitality":   {"预约规模不符", "重新核对接待名额", "接待凭单缺失", "补录接待凭单", "预约已撤销"},
	"support":       {"受理范围不符", "对照受理范围重计", "受理依据缺失", "补录受理依据", "重复受理"},
	"commerce":      {"结算数量不符", "逐项核对结算数量", "业务凭单缺失", "补齐业务凭单", "来源单据已作废"},
	"operations":    {"资源数不符", "按清单重核资源", "变更依据缺失", "补录变更依据", "变更窗口已失效"},
}

func intakeState(state string) bool {
	return state == "intake_review" || state == "intake_hold"
}

func (p *Recipe) addIntakeSteps() {
	first, ok := p.step(nil, "create")
	if !ok {
		return
	}
	rules := intakeByGroup[p.SceneGroup]
	p.States["intake_review"] = "进件待复核"
	p.States["intake_hold"] = "异常隔离"
	p.States["intake_void"] = "进件终止"
	p.Labels["review_status"] = "进件复核"
	p.Labels["review_revision"] = "复核版本"
	resolve := func(issue, remedy string) Step {
		return Step{From: "intake_hold", Action: "resolve", To: "intake_review", Label: remedy + "后重提",
			When: map[string]string{"review_issue": issue}, Fields: []Field{{Key: "review_remedy", Label: "处置措施", Options: []string{remedy}}}}
	}
	p.Steps = append(p.Steps,
		Step{From: "intake_review", Action: "inspect", To: first.To, Label: "复核" + p.Object + "数量",
			Fields: []Field{{Key: "verified_qty", Label: "实核数量（" + p.Unit + "，须与登记相符）", Min: 1, Max: first.Max}}},
		Step{From: "intake_review", Action: "exception", To: "intake_hold", Label: "隔离异常进件",
			Fields: []Field{{Key: "review_issue", Label: "隔离原因", Options: []string{rules.reconcile, rules.missing, rules.invalid}}}},
		resolve(rules.reconcile, rules.correction), resolve(rules.missing, rules.supplement),
		Step{From: "intake_hold", Action: "cancel", To: "intake_void", Label: "终止进件"})
}

// Intake transitions precede domain work. A successful check hands the
// original facts back to the recipe without rerunning create under a new
// scene. Reservation changes are checked against the current capacity.
func (p Recipe) reviewIntake(ctx Context, current Record, step Step, cmd Command) (Record, string) {
	next := current.clone()
	next.State = step.To
	next.NextActions = nil
	next.Fields["review_revision"] = strconv.Itoa(current.Revision + 1)
	switch cmd.Action {
	case "inspect":
		if cmd.Fields["verified_qty"] != strconv.Itoa(current.Quantity) {
			return Record{}, "invalid_quantity"
		}
		if need := p.held(next); need > 0 && p.used(ctx)+need > p.limit(ctx) {
			return Record{}, "capacity_exceeded"
		}
		delete(next.Fields, "review_issue")
		delete(next.Fields, "review_remedy")
		next.Fields["review_status"] = "通过"
		next.Fields["verified_qty"] = cmd.Fields["verified_qty"]
		p.selectProgress(&next)
	case "exception":
		delete(next.Fields, "review_remedy")
		next.Fields["review_issue"] = cmd.Fields["review_issue"]
		next.Fields["review_status"] = "隔离"
	case "resolve":
		next.Fields["review_remedy"] = cmd.Fields["review_remedy"]
		next.Fields["review_status"] = "已纠正"
	case "cancel":
		next.Fields["review_status"] = "终止"
	default:
		return Record{}, "state_conflict"
	}
	return next, ""
}
