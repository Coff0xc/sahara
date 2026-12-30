package bizsim

import (
	"slices"
	"strconv"
)

func init() {
	for _, group := range []string{"business", "retail", "agriculture", "construction"} {
		RegisterDomain(group, serviceDomain(serviceGoods))
	}
	for _, group := range []string{"payments", "finance"} {
		RegisterDomain(group, serviceDomain(serviceAccounts))
	}
	for _, group := range []string{"education", "gov", "healthcare", "hospitality", "research"} {
		RegisterDomain(group, serviceDomain(serviceFacilities))
	}
	for _, group := range []string{"media", "web3", "internet"} {
		RegisterDomain(group, serviceDomain(serviceDigital))
	}
}

// Keep the state caption next to each transition; commands always use the
// fixed action vocabulary, even when their labels differ across industries.
type serviceStage struct {
	step  Step
	title string
}

func svcStart(state, title, label string, fields ...Field) serviceStage {
	return svcMove("", "create", state, title, label, fields...)
}
func svcMove(from, action, to, title, label string, fields ...Field) serviceStage {
	return serviceStage{Step{From: from, Action: action, To: to, Label: label, Fields: fields}, title}
}
func svcPart(from, action, to, title, label string, limit int) serviceStage {
	stage := svcMove(from, action, to, title, label)
	stage.step.Min, stage.step.Max, stage.step.Partial = 1, limit, true
	return stage
}
func svcIf(stage serviceStage, key, value string) serviceStage {
	stage.step.When = map[string]string{key: value}
	return stage
}
func svcChoice(key, label string, options ...string) Field {
	return Field{Key: key, Label: label, Options: options}
}
func svcCount(key, label string, low, high int) Field {
	return Field{Key: key, Label: label, Min: low, Max: high}
}

// Intake and terminal records hold no capacity. The first accepted
// transition holds the outstanding quantity until handoff or closure.
func svcPlan(object, unit string, capacity, limit int, first serviceStage, rest ...serviceStage) Recipe {
	first.step.Min, first.step.Max = 1, limit
	p := Recipe{Object: object, Unit: unit, Capacity: capacity, States: map[string]string{first.step.To: first.title, "cancelled": "已撤回"}, Labels: map[string]string{}, Steps: []Step{first.step}}
	// A final receipt or signoff after a full handoff never keeps
	// inventory, indexing capacity or advertising slots on hold.
	released := map[string]bool{first.step.To: true}
	for _, s := range rest {
		if s.step.Partial {
			released[s.step.To] = true
		}
	}
	for _, s := range rest {
		p.States[s.step.To] = s.title
		if !released[s.step.From] && !slices.Contains(p.Reserved, s.step.From) {
			p.Reserved = append(p.Reserved, s.step.From)
		}
		p.Steps = append(p.Steps, s.step)
	}
	p.Steps = append(p.Steps, Step{From: first.step.To, Action: "cancel", To: "cancelled", Label: "撤回申请"})
	return p
}

// Record the complementary count on a split, never accepting a component
// larger than its parent. A later correction preserves the initial count.
func svcSplit(p Recipe, key, complement, title string) Recipe {
	p.Labels[complement] = title
	p.Check = func(_ Context, _ *Record, c Command, next *Record) string {
		if value, ok := c.Fields[key]; ok {
			n, err := strconv.Atoi(value)
			if err != nil || n > next.Quantity {
				return "invalid_fields"
			}
			next.Fields[complement] = strconv.Itoa(next.Quantity - n)
		}
		return ""
	}
	return p
}

// A batch with exceptions cannot be signed off until its discrepancies
// have been resolved. Partial sign-off is bounded by the original count.
func svcReview(object, unit, open, inspect, problem, fix, finish string, limit int) Recipe {
	p := svcPlan(object, unit, limit*4, limit,
		svcStart("pending", "待核对", open),
		svcMove("pending", "inspect", "checked", "已核对", inspect, svcCount("issues", problem, 0, limit)),
		svcIf(svcMove("checked", "resolve", "corrected", "已修正", fix, svcChoice("correction", "处理方式", "补录", "更正", "复核确认")), "result", "需修正"),
		svcIf(svcPart("checked", "sign", "closed", "已归档", finish, limit), "result", "无差异"),
		svcPart("corrected", "sign", "closed", "已归档", finish, limit))
	p.Labels["result"], p.Labels["matched"] = "核对结果", "首次相符数量"
	p.Check = func(_ Context, _ *Record, c Command, next *Record) string {
		if c.Action == "inspect" {
			issues, err := strconv.Atoi(c.Fields["issues"])
			if err != nil || issues > next.Quantity {
				return "invalid_fields"
			}
			next.Fields["matched"] = strconv.Itoa(next.Quantity - issues)
			next.Fields["result"] = "无差异"
			if issues > 0 {
				next.Fields["result"] = "需修正"
			}
		}
		if c.Action == "resolve" {
			next.Fields["result"] = "已修正"
		}
		return ""
	}
	return p
}

// Budgets are synthetic planning units. No currency, account, transfer or
// external system participates. Only verified units may be consumed.
func svcBudget(object, unit, apply, verify, release string, limit int) Recipe {
	return svcPlan(object, unit, limit*3, limit,
		svcStart("planned", "待核定", apply, svcChoice("phase", "计划期", "首期", "中期", "末期")),
		svcMove("planned", "inspect", "verified", "核定完毕", verify, svcChoice("basis", "核定依据", "计划表", "验收表")),
		svcMove("verified", "allocate", "earmarked", "已预留", "锁定模拟额度"),
		svcPart("earmarked", "handover", "used", "登记完毕", release, limit),
		svcMove("verified", "cancel", "cancelled", "已撤回", "退回计划"))
}
