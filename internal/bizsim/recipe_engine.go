package bizsim

import (
	"maps"
	"slices"
	"strconv"
	"strings"
)

var recipeLabels = map[string]string{
	"scene_version": "场景版本", "arrival_tick": "到达时刻", "demand": "本片需求", "backlog": "本片积压",
	"processed": "累计办理", "remaining": "剩余数量", "capacity": "总额度", "available": "可用额度",
	"source_resource": "来源业务", "source_id": "上游单号",
}

func recipeAction(action string) bool {
	switch action {
	case "create", "inspect", "rework", "reinspect", "stock", "ship", "allocate", "depart", "handover", "sign",
		"exception", "resolve", "assign", "checkin", "extend", "checkout", "clean", "cancel", "escalate", "followup", "reopen":
		return true
	}
	return false
}

func (p *Recipe) prepare() {
	if p.Labels == nil {
		p.Labels = make(map[string]string)
	}
	p.addIntakeSteps()
	for key, label := range recipeLabels {
		if p.Labels[key] == "" {
			p.Labels[key] = label
		}
	}
	for i := range p.Steps {
		s := &p.Steps[i]
		if s.Fields == nil {
			s.Fields = []Field{}
		}
		if s.Partial {
			if key := p.progressKey(*s); key != "processed" {
				p.Labels[key] = s.Label + "（累计）"
			}
		}
		for _, f := range s.Fields {
			if p.Labels[f.Key] == "" {
				p.Labels[f.Key] = f.Label
			}
		}
	}
}

// A single batch stage needs no extra storage. Multiple stages retain
// separate totals so that a pause, correction or handoff never consumes
// the next stage's allowance. The generic pair describes the active stage.
func (p Recipe) progressKey(step Step) string {
	multi := false
	for _, other := range p.Steps {
		if other.Partial && (other.From != step.From || other.Action != step.Action || other.To != step.To) {
			multi = true
			break
		}
	}
	if !multi {
		return "processed"
	}
	return "part_" + businessDigest([]byte(step.From + "/" + step.Action + "/" + step.To))[:10]
}

func (p Recipe) selectProgress(row *Record) {
	for _, s := range p.Steps {
		if !s.Partial || !s.matches(row.State, row.Fields) {
			continue
		}
		if key := p.progressKey(s); key != "processed" {
			n, _ := strconv.Atoi(row.Fields[key])
			row.Fields["processed"] = strconv.Itoa(n)
			row.Fields["remaining"] = strconv.Itoa(row.Quantity - n)
		}
		return
	}
}

func (s Step) matches(state string, fields map[string]string) bool {
	if s.From != state {
		return false
	}
	for key, value := range s.When {
		if v, ok := fields[key]; !ok || v != value {
			return false
		}
	}
	return true
}

func (p Recipe) step(current *Record, action string) (Step, bool) {
	var state string
	var fields map[string]string
	if current != nil {
		state, fields = current.State, current.Fields
	}
	var selected Step
	for _, s := range p.Steps {
		if s.Action == action && s.matches(state, fields) {
			if selected.Action != "" {
				return Step{}, false
			}
			selected = s
		}
	}
	return selected, selected.Action != ""
}

func (s Step) validate(cmd Command) string {
	if cmd.Quantity < s.Min || cmd.Quantity > s.Max {
		return "invalid_quantity"
	}
	if len(s.Fields) != len(cmd.Fields) {
		return "invalid_fields"
	}
	for _, field := range s.Fields {
		v, ok := cmd.Fields[field.Key]
		if !ok || recipeLabels[field.Key] != "" {
			return "invalid_fields"
		}
		if len(field.Options) > 0 {
			if !slices.Contains(field.Options, v) {
				return "invalid_fields"
			}
		} else if n, err := strconv.Atoi(v); err != nil || n < field.Min || n > field.Max || strconv.Itoa(n) != v {
			return "invalid_fields"
		}
	}
	return ""
}

func (p Recipe) limit(ctx Context) int {
	if ctx.Scene.Version == 0 {
		return p.Capacity
	}
	pulse := ctx.Scene.At(p.SceneGroup, ctx.Tick)
	first, _ := p.step(nil, "create")
	return max(min(first.Max, p.Capacity), int(int64(p.Capacity)*int64(100+pulse.Capacity)/200))
}

// Untouched arrivals are offers, not reservations. Only accepted records
// consume capacity. An arriving slowdown never invalidates an existing hold.
func (p Recipe) held(r Record) int {
	if !slices.Contains(p.Reserved, r.State) {
		return 0
	}
	n, _ := strconv.Atoi(r.Fields["processed"])
	return max(0, r.Quantity-n)
}

func (p Recipe) used(ctx Context) int {
	n := 0
	for _, r := range ctx.Records {
		if r.Revision > 1 || strings.HasPrefix(r.ID, "BIZ-") {
			n += p.held(r)
		}
	}
	return n
}

func recipeView(ctx Context) []Record {
	p := profiles[ctx.Resource]
	used := p.used(ctx)
	capacity := max(used, p.limit(ctx))
	for i := range ctx.Records {
		r := &ctx.Records[i]
		if r.Fields == nil {
			r.Fields = make(map[string]string)
		}
		r.Fields["capacity"] = strconv.Itoa(capacity)
		r.Fields["available"] = strconv.Itoa(capacity - used)
		r.NextActions = []string{}
		for _, step := range p.Steps {
			if step.matches(r.State, r.Fields) && !slices.Contains(r.NextActions, step.Action) &&
				(intakeState(r.State) || p.Guard == nil || p.Guard(ctx, *r, step)) {
				r.NextActions = append(r.NextActions, step.Action)
			}
		}
	}
	return ctx.Records
}

func reduceRecipe(ctx Context, current *Record, cmd Command) (Record, string) {
	p := profiles[ctx.Resource]
	step, ok := p.step(current, cmd.Action)
	if !ok || !recipeAction(cmd.Action) || p.States[step.To] == "" {
		return Record{}, "state_conflict"
	}
	if reason := step.validate(cmd); reason != "" {
		return Record{}, reason
	}
	if current != nil && intakeState(current.State) {
		return p.reviewIntake(ctx, *current, step, cmd)
	}
	next := Record{FlowVersion: 1, Quantity: cmd.Quantity, Fields: map[string]string{
		"scene_version": strconv.Itoa(ctx.Scene.Version), "arrival_tick": strconv.FormatInt(ctx.Tick, 10),
	}}
	oldHold := 0
	if current != nil {
		next = current.clone()
		if current.Revision > 1 || strings.HasPrefix(current.ID, "BIZ-") {
			oldHold = p.held(*current)
		}
		delete(next.Fields, "queued_after")
		// Keep intake-only evidence on its own receipt. Subsequent work
		// retains the status without consuming two more domain fields.
		if next.Fields["review_status"] == "通过" {
			delete(next.Fields, "review_revision")
			delete(next.Fields, "verified_qty")
		}
	}
	next.State = step.To
	maps.Copy(next.Fields, cmd.Fields)
	if step.Partial {
		key := p.progressKey(step)
		done, _ := strconv.Atoi(next.Fields[key])
		if current == nil || cmd.Quantity <= 0 || done < 0 || done > next.Quantity-cmd.Quantity {
			return Record{}, "invalid_quantity"
		}
		done += cmd.Quantity
		if done < next.Quantity {
			next.State = current.State
		}
		next.Fields["processed"] = strconv.Itoa(done)
		next.Fields[key] = next.Fields["processed"]
		next.Fields["remaining"] = strconv.Itoa(next.Quantity - done)
	}
	if p.Check != nil {
		// Hooks can annotate domain facts, but cannot change the transition,
		// source binding, clock, counters or object identity.
		proposal := next.clone()
		if code := p.Check(ctx, current, cmd, &proposal); code != "" {
			return Record{}, code
		}
		for k, v := range proposal.Fields {
			if recipeLabels[k] == "" && !strings.HasPrefix(k, "part_") {
				next.Fields[k] = v
			}
		}
	}
	p.selectProgress(&next)
	if need := p.held(next) - oldHold; need > 0 && p.used(ctx)+need > p.limit(ctx) {
		return Record{}, "capacity_exceeded"
	}
	next.NextActions = nil
	return next, ""
}
