package bizsim

import (
	"crypto/sha256"
	"encoding/binary"
	"slices"
	"strconv"
	"strings"
)

// IntakePolicy applies only to fresh simulated arrivals. Variant is a
// preference, never a way to override an inherited field or a recipe check.
type IntakePolicy struct {
	resource    string
	unix        int64
	tickSeconds int
	Variant     int  `json:"variant"`
	Review      bool `json:"review"`
}

// SampleIntake is a read-only projection of the very same unclaimed row
// produced by the workspace seeder. No receipt or workspace is consulted.
func (s Scene) SampleIntake(resource string, tick int64) (Record, bool) {
	loadRecipes()
	if _, ok := profiles[resource]; !ok || tick < 0 || tick > 410244480 || (s.Version != 0 && s.Validate() != nil) {
		return Record{}, false
	}
	for _, r := range recipeSeeds(Context{Scene: s, Tick: tick, Resource: resource}) {
		if r.Tick == tick {
			return r, true
		}
	}
	return Record{}, false
}

// Intake uses the difference of cumulative quotas, staggered by resource
// and seed. Exactly ReviewPercent slices are sampled in every hundred.
// Repeated reads, skipped ticks and replica clock catch-up need no state.
func (s Scene) Intake(group string, tick int64, resource string) IntakePolicy {
	if tick < 0 || tick > 410244480 || resource == "" || len(resource) > 128 || s.Validate() != nil {
		return IntakePolicy{}
	}
	for _, g := range s.Industries {
		if g.Group == group && g.Variant != 0 {
			key := sha256.Sum256([]byte(strconv.FormatInt(s.Seed, 10) + "/" + resource))
			offset := int64(binary.BigEndian.Uint32(key[:4]) % 100)
			rate := int64(g.ReviewPercent)
			q := IntakePolicy{resource: resource, Variant: g.Variant, Review: (tick*rate+offset)%100+rate >= 100}
			if group == "operations" {
				q.unix = s.StartUnix + tick*int64(s.TickSeconds)
				q.tickSeconds = s.TickSeconds
			}
			return q
		}
	}
	return IntakePolicy{}
}

// Prefer only interprets known business fields. Never infer urgency from
// option order, zone names unrelated to stock rotation, or identifiers.
func (q IntakePolicy) Prefer(f Field) (string, bool) {
	info, ok := Resource(q.resource)
	if !ok || q.Variant < 1 || q.Variant > 3 {
		return "", false
	}
	if len(f.Options) == 0 && info.SceneGroup == "operations" {
		return q.window(f)
	}
	if len(f.Options) < 2 {
		return "", false
	}
	var choices [3]string
	switch {
	case f.Key == "band" && info.Group == "coldchain":
		choices = [3]string{"15至25", "2至8", "2至8"}
	case f.Key == "tier" && info.SceneGroup == "operations":
		return q.threshold(f)
	case f.Key == "zone" && (info.Group == "supply" || info.ID == "retail-stock-movement"):
		choices = [3]string{"常规区", "周转区", ""}
	case f.Key == "shift" && info.SceneGroup == "operations":
		return q.schedule(f)
	case f.Key == "account" && info.SceneGroup == "operations":
		choices = [3]string{"日常", "", "专项"}
	case f.Key == "wrapper" && info.ID == "paper-packing":
		choices = [3]string{"牛皮纸", "", "防潮膜"}
	case f.Key == "category" && info.ID == "ics-alarm-summary":
		choices = [3]string{"采样缺口", "离线", "读数异常"}
	case f.Key == "round" && (info.ID == "retail-coupon-campaign" || info.ID == "retail-loyalty-program" || info.ID == "web3-nft-collections"):
		choices = [3]string{"首批", "追加", ""}
	case f.Key == "category" && (info.ID == "internet-content-review" || info.ID == "media-editorial-calendar"):
		choices = [3]string{"资讯", "简报", "专题"}
	case f.Key == "purpose" && info.ID == "additive-dispatch":
		choices = [3]string{"留样", "外观评审", "装配验证"}
	default:
		return "", false
	}
	value := choices[q.Variant-1]
	return value, value != "" && slices.Contains(f.Options, value)
}

// The normal lane uses the wider limit. Time-critical and complex work
// require the tighter target, so identical measurements can branch differently.
func (q IntakePolicy) threshold(f Field) (string, bool) {
	if len(f.Options) != 2 {
		return "", false
	}
	for _, unit := range [...]string{"微秒", "毫秒", "秒", "分钟", "℃"} {
		a, ok1 := strings.CutSuffix(f.Options[0], unit)
		b, ok2 := strings.CutSuffix(f.Options[1], unit)
		if !ok1 || !ok2 {
			continue
		}
		x, err1 := strconv.Atoi(a)
		y, err2 := strconv.Atoi(b)
		if err1 != nil || err2 != nil || x <= 0 || y <= 0 || x == y {
			return "", false
		}
		if (x > y) == (q.Variant == 1) {
			return f.Options[0], true
		}
		return f.Options[1], true
	}
	return "", false
}
