package study

import (
	"encoding/json"
	"fmt"
)

type BehaviorFiles struct {
	Plan, Data, Development, Truth []byte
}

// BehaviorExample is a deterministic contract fixture. Its deliberate ties,
// overlaps, errors and absences exercise reporting, not empirical realism.
func BehaviorExample(axis string) (BehaviorFiles, error) {
	labels := behaviorLabels(axis)
	if len(labels) == 0 {
		return BehaviorFiles{}, ErrBehaviorPlan
	}
	plan := behaviorPlan{Format: "sahara-behavior-plan-v1", Source: "fixture", Axis: axis,
		Features: "task_mix", Entry: "http", Arm: "single", Language: "zh-CN",
		Build: behaviorDigest([]byte("fixture-build")), Conditions: behaviorDigest([]byte("fixture-conditions")), Consent: true}
	data := behaviorDataset{Format: "sahara-behavior-data-v1", Source: plan.Source}
	dev := behaviorJudgments{Format: "sahara-behavior-labels-v1", Source: plan.Source, Part: "development"}
	truth := dev
	truth.Part = "test"
	id := func(kind string, index int) string {
		return behaviorDigest([]byte(fmt.Sprintf("fixture/%s/%s/%d", axis, kind, index)))[:32]
	}
	point := func(ref string, c int) behaviorSummary {
		actions := 8 << c
		distinct, retries := actions/2, 0
		return behaviorSummary{Ref: ref, Status: "complete", Actions: actions, Elapsed: 1024 << (2 * c), Distinct: &distinct, Retries: &retries}
	}
	for _, split := range []string{"train", "calibration", "test"} {
		n := map[string]int{"train": behaviorMinTrain, "calibration": behaviorMinCalibration, "test": 9}[split]
		for c, label := range labels {
			for i := 0; i < n; i++ {
				index := len(plan.Roster)
				slot := behaviorUnit{Ref: id("ref", index), Unit: id("unit", index), Task: id("group", index), Split: split}
				plan.Roster = append(plan.Roster, slot)
				r := point(slot.Ref, c)
				l := behaviorLabel{Ref: slot.Ref, Label: label}
				if split == "test" {
					switch i {
					case 1:
						r = point(slot.Ref, (c+1)%len(labels))
					case 2:
						r = point(slot.Ref, 0)
						r.Elapsed *= 4
					case 3:
						r.Elapsed = 1
					case 4:
						r = behaviorSummary{Ref: slot.Ref, Status: "incomplete"}
					case 5:
						truth.Rows = append(truth.Rows, l)
						continue
					case 6:
						r = behaviorSummary{Ref: slot.Ref, Status: "withdrawn"}
					case 7:
						data.Rows = append(data.Rows, r)
						continue
					case 8:
						l.Label = "unresolved"
						if c == 0 && axis != "actor" {
							l.Label = "unseen"
						}
					}
					if r.Status != "withdrawn" {
						truth.Rows = append(truth.Rows, l)
					}
				} else {
					if split == "calibration" && i < 2 {
						r.Elapsed *= 8
					}
					dev.Rows = append(dev.Rows, l)
				}
				data.Rows = append(data.Rows, r)
			}
		}
	}
	repeat := plan.Roster[0]
	repeat.RepeatOf = repeat.Ref
	repeat.Ref = id("ref", len(plan.Roster))
	plan.Roster = append(plan.Roster, repeat)
	encode := func(x any) []byte {
		buf, _ := json.MarshalIndent(x, "", "  ")
		return append(buf, '\n')
	}
	raw := encode(plan)
	pin := behaviorDigest(raw)
	data.Plan, dev.Plan, truth.Plan = pin, pin, pin
	return BehaviorFiles{Plan: raw, Data: encode(data), Development: encode(dev), Truth: encode(truth)}, nil
}
