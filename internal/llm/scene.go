package llm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

var sceneGroups = []string{"manufacturing", "logistics", "hospitality", "support", "commerce", "operations"}

type SceneFeedback struct {
	Deployed map[string]int
	Active   *bizsim.Scene
	// Observed holds coarse preflight frequency bands, never individual events.
	Observed map[string][3]int
	// Committed counts authenticated sensor confirmations only.
	Committed map[string][3]int
	// Reviews is the verified subset of committed updates, never inferred from reads.
	Reviews map[string][3]int
}

type SceneProposal struct {
	Scene      bizsim.Scene
	Model      string
	CallID     string
	Reserved   bool
	UsageState string
	Usage      *TokenUsage
	Price      string
}

// Only fixed group names and numeric aggregates can enter the prompt. Do not
// serialize the site, active plan, release cards, operator or request ID.
type sceneFacts struct {
	Groups    []string   `json:"groups"`
	Deployed  []int      `json:"deployed"`
	Prior     [][4]int   `json:"prior,omitempty"`
	Recent    [][][4]int `json:"recent,omitempty"`
	Observed  []*[3]int  `json:"observed_hour"`
	Committed []*[3]int  `json:"committed_hour"`
	Reviews   []*[3]int  `json:"review_hour"`
	Focus     []int      `json:"focus,omitempty"`
}

func sceneContext(input SceneFeedback, now time.Time) (sceneFacts, bool) {
	f := sceneFacts{Groups: sceneGroups}
	if input.Active != nil && input.Active.Validate() != nil {
		return f, false
	}
	for _, group := range sceneGroups {
		n := input.Deployed[group]
		if n < 0 || n > 10000000 {
			return f, false
		}
		f.Deployed = append(f.Deployed, n)
		var observed *[3]int
		if bands, ok := input.Observed[group]; ok {
			for _, band := range bands {
				if band < 0 || band > 5 {
					return f, false
				}
			}
			observed = &bands
		}
		f.Observed = append(f.Observed, observed)
		var committed *[3]int
		if bands, ok := input.Committed[group]; ok {
			if bands == [3]int{} || slices.Min(bands[:]) < 0 || slices.Max(bands[:]) > 5 {
				return f, false
			}
			committed = &bands
			if n > 0 {
				f.Focus = append(f.Focus, len(f.Deployed))
			}
		}
		f.Committed = append(f.Committed, committed)
		var reviews *[3]int
		if bands, ok := input.Reviews[group]; ok {
			if committed == nil || bands == [3]int{} || slices.Min(bands[:]) < 0 || slices.Max(bands[:]) > committed[1] {
				return f, false
			}
			reviews = &bands
		}
		f.Reviews = append(f.Reviews, reviews)
		if s := input.Active; s != nil {
			for _, g := range s.Industries {
				if g.Group == group {
					f.Prior = append(f.Prior, [4]int{g.Demand, g.Capacity, g.Variant, g.ReviewPercent})
				}
			}
			end := s.Tick(now)
			var curve [][4]int
			for t := max(int64(0), end-3); t <= end; t++ {
				p := s.At(group, t)
				curve = append(curve, [4]int{p.Demand, p.Capacity, p.Completed, p.Backlog})
			}
			f.Recent = append(f.Recent, curve)
		}
	}
	return f, true
}

// Give the schema without a specimen plan. A complete numeric example
// can be copied unchanged, ignoring the site's confirmed activity.
const sceneInstruction = `Invent a fictional business cycle. Output only a compact JSON object with exactly these keys and integer values:
"seconds": tick length 10..600.
"loads": six distinct [demand,capacity,variant,review_percent] in groups order. 5<=demand<=capacity<=100, first two within 25 of prior. Variant 1 routine, 2 time-critical, 3 complex. Review 5..60%. Use committed_hour [creates,updates,cancels] and its review_hour subset [passed,held,corrected] to choose mix and checks. More holds than corrections: raise checks to at least 25%. Favor routine work under strain. observed_hour [reads,writes,rejections] is preflight only. Bands 0..5 mean 0,1,2-5,6-20,21-100,101+. Null unknown, never infer recovery.
"events": two causal [group,kind,tick,duration,percent,parent]. Group 1..6, kind 1 demand surge or 2 capacity loss, duration 2..24, percent 10..60. Weigh confirmed frequencies against recent [demand,capacity,completed,backlog]; avoid worsening queues. FIRST group MUST be in focus if given, else prefer deployed. First tick and parent zero. Second group DIFFERENT, tick 1..12, parent 1. No prose.`

func decodeScene(data []byte, f sceneFacts, previous *bizsim.Scene, out *bizsim.Scene) bool {
	var plan struct {
		Seconds int     `json:"seconds"`
		Loads   [][]int `json:"loads"`
		Events  [][]int `json:"events"`
	}
	// Null in an integer slice otherwise silently decodes to zero.
	if _, ok := providerObject(data, "seconds", "loads", "events"); !ok || bytes.Contains(data, []byte("null")) || !decodeAdvice(data, &plan, true) ||
		plan.Seconds < 10 || plan.Seconds > 600 || len(plan.Loads) != len(sceneGroups) || len(plan.Events) < 2 || len(plan.Events) > 5 {
		return false
	}
	out.TickSeconds = plan.Seconds
	var varied bool
	for i, p := range plan.Loads {
		if len(p) != 4 || p[0] < 5 || p[0] > p[1] || p[1] > 100 || p[2] < 1 || p[2] > 3 || p[3] < 5 || p[3] > 60 {
			return false
		}
		if len(f.Prior) > 0 {
			for k, x := range p[:2] {
				if d := x - f.Prior[i][k]; d < -25 || d > 25 {
					return false
				}
			}
		}
		// A hold-heavy window enforces a floor even if the provider overlooks
		// it. The bands indicate pressure, not the count of outstanding cases.
		if r := f.Reviews[i]; r != nil && r[1] > r[2] {
			p[3] = max(25, p[3])
		}
		varied = varied || !slices.Equal(p[:2], plan.Loads[0][:2])
		out.Industries = append(out.Industries, bizsim.Industry{Group: sceneGroups[i], Demand: p[0], Capacity: p[1], Variant: p[2], ReviewPercent: p[3]})
	}
	if !varied {
		return false
	}
	covered := !slices.ContainsFunc(f.Deployed, func(n int) bool { return n > 0 })
	for i, v := range plan.Events {
		if len(v) != 6 || v[0] < 1 || v[0] > 6 || v[1] < 1 || v[1] > 2 || v[2] < 0 || v[2] >= 144 || v[3] < 2 || v[3] > 24 || v[4] < 10 || v[4] > 60 {
			return false
		}
		e := bizsim.SceneEvent{Group: sceneGroups[v[0]-1], Kind: []string{"surge", "slowdown"}[v[1]-1], Tick: int64(v[2]), Duration: v[3], Percent: v[4], Parent: v[5]}
		if i == 0 {
			if e.Tick != 0 || e.Parent != 0 || len(f.Focus) > 0 && !slices.Contains(f.Focus, v[0]) {
				return false
			}
		} else {
			if e.Parent < 1 || e.Parent > i || e.Tick < out.Events[i-1].Tick {
				return false
			}
			p := out.Events[e.Parent-1]
			if p.Group == e.Group || e.Tick <= p.Tick || e.Tick > p.Tick+12 {
				return false
			}
		}
		covered = covered || f.Deployed[v[0]-1] > 0
		out.Events = append(out.Events, e)
	}
	if previous != nil && slices.Equal(previous.Industries, out.Industries) && slices.Equal(previous.Events, out.Events) {
		return false
	}
	return covered && out.Validate() == nil
}

// GenerateScene returns an executable plan only after typed validation AND
// durable settlement. Failed calls carry bounded accounting metadata only.
func GenerateScene(ctx context.Context, cfg AdviceConfig, version int, now time.Time, input SceneFeedback) (SceneProposal, string) {
	if cfg.Managed == nil || cfg.Managed.Slot != 0 || cfg.Managed.RuleCap != 0 || cfg.Validate() != nil {
		return SceneProposal{}, "invalid_config"
	}
	f, ok := sceneContext(input, now)
	if !ok || version < 1 || version > 2147483647 || now.Unix() < 1577836800 || now.Unix() >= 4102444800 {
		return SceneProposal{}, "invalid_input"
	}
	facts, err := json.Marshal(f)
	if err != nil || len(facts) > MaxAdviceInput {
		return SceneProposal{}, "invalid_input"
	}
	plan := bizsim.Scene{Version: version, StartUnix: now.Unix()}

	receipt := managedChoice(ctx, cfg.Endpoint, cfg, "scene_generate", sceneInstruction, facts, func(data []byte) bool {
		// Use the accepted output for reproducible phase offsets, never as code.
		digest := sha256.Sum256(data)
		plan.Seed = 1 + int64(binary.BigEndian.Uint32(digest[:4])%2147483647)
		return decodeScene(data, f, input.Active, &plan)
	})
	result := SceneProposal{Model: cfg.Model, CallID: receipt.callID, Reserved: receipt.reserved, UsageState: receipt.usage.state, Usage: receipt.usage.tokens, Price: receipt.price}
	if receipt.reason == "" {
		result.Scene = plan
	}
	return result, receipt.reason
}
