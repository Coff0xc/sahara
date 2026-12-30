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
	Groups   []string   `json:"groups"`
	Deployed []int      `json:"deployed"`
	Prior    [][2]int   `json:"prior,omitempty"`
	Recent   [][][4]int `json:"recent,omitempty"`
	Observed []*[3]int  `json:"observed_hour"`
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
		if s := input.Active; s != nil {
			for _, g := range s.Industries {
				if g.Group == group {
					f.Prior = append(f.Prior, [2]int{g.Demand, g.Capacity})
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

const sceneInstruction = `Design the next cycle of an isolated fictional business simulation. Return ONLY compact JSON with 3 exact keys: {"seconds":60,"loads":[[55,66],[50,60],[30,42],[35,50],[70,85],[40,60]],"events":[[5,1,0,8,40,0],[2,1,2,8,25,1],[4,1,5,6,15,2]]}. Invent your own values. All entries integers. seconds=10..600 per tick. loads=6 [demand,capacity] pairs in groups order, each value 5..100, demand<=capacity. deployed gives service counts per group; include at least one deployed group among events if any deployed. If prior loads exist, keep EACH value within 25 of prior. Use recent per-group tick histories [demand,capacity,completed,backlog] oldest first: relieve persistent queues, adjust capacity to throughput. Change the plan. Events: create 2-5 causal events across industries, each [groupNumber,kind,startTick,duration,percent,parent]. Groups numbered 1..6 in listed order. Kind 1=demand surge, 2=capacity slowdown. First event starts at 0 with parent 0. Each subsequent event is a plausible consequence in a DIFFERENT group from its parent; parent is an earlier event NUMBER starting at 1. Start 1..12 ticks after parent in chronological order. Duration 2..24 ticks. Percent 10..60. No overlapping events within a group. No prose, commands, identities or other fields.`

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
	for i, p := range plan.Loads {
		if len(p) != 2 || p[0] < 5 || p[0] > p[1] || p[1] > 100 {
			return false
		}
		if len(f.Prior) > 0 {
			for k, x := range p {
				if d := x - f.Prior[i][k]; d < -25 || d > 25 {
					return false
				}
			}
		}
		out.Industries = append(out.Industries, bizsim.Industry{Group: sceneGroups[i], Demand: p[0], Capacity: p[1]})
	}
	covered := !slices.ContainsFunc(f.Deployed, func(n int) bool { return n > 0 })
	for i, v := range plan.Events {
		if len(v) != 6 || v[0] < 1 || v[0] > 6 || v[1] < 1 || v[1] > 2 || v[2] < 0 || v[2] >= 144 || v[3] < 2 || v[3] > 24 || v[4] < 10 || v[4] > 60 {
			return false
		}
		e := bizsim.SceneEvent{Group: sceneGroups[v[0]-1], Kind: []string{"surge", "slowdown"}[v[1]-1], Tick: int64(v[2]), Duration: v[3], Percent: v[4], Parent: v[5]}
		if i == 0 {
			if e.Tick != 0 || e.Parent != 0 {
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
	const activity = " observed_hour follows group order. Null means no observed data. Each triple is [read,change,rejection] frequency bands for simulation preflights over the last hour. Reads include automatic polling. These are not user counts or committed transactions. Bands 0..5 mean zero, one, 2-5, 6-20, 21-100, over 100. Prioritize active changes for event selection and increase support capacity for frequent rejections."
	receipt := managedChoice(ctx, cfg.Endpoint, cfg, "scene_generate", sceneInstruction+activity, facts, func(data []byte) bool {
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
