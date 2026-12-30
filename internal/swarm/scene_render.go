package swarm

import (
	"encoding/json"
	"time"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

// The common flow describes a synthetic workload, not ledger transactions.
// Keep immutable examples and their capture times distinguishable from live
// fields, including when a supported metric happens to match its baseline.
type sceneWindow struct {
	Simulated   bool         `json:"simulated"`
	Projected   bool         `json:"projected"`
	Version     int          `json:"version"`
	Group       string       `json:"group"`
	Tick        int64        `json:"tick"`
	TickSeconds int          `json:"tick_seconds"`
	AsOf        string       `json:"as_of"`
	Opening     int          `json:"opening_backlog"`
	Flow        bizsim.Pulse `json:"flow"`
	Event       *sceneEffect `json:"event,omitempty"`
}

type sceneEffect struct {
	Number  int         `json:"number"`
	Start   int64       `json:"start_tick"`
	Until   int64       `json:"end_tick_exclusive"`
	Percent int         `json:"percent"`
	Parent  *sceneCause `json:"parent,omitempty"`
}

type sceneCause struct {
	Number int          `json:"number"`
	Group  string       `json:"group"`
	Start  int64        `json:"start_tick"`
	Flow   bizsim.Pulse `json:"flow_at_start"`
}

func windowAt(scene bizsim.Scene, group string, tick int64) sceneWindow {
	at := time.Unix(scene.StartUnix+tick*int64(scene.TickSeconds), 0).UTC()
	p := scene.At(group, tick)
	w := sceneWindow{Simulated: true, Version: scene.Version, Group: group, Tick: tick, TickSeconds: scene.TickSeconds,
		AsOf: at.Format(time.RFC3339), Opening: p.Backlog - p.Demand + p.Completed, Flow: p}
	if n := scene.EventAt(group, tick); n != 0 {
		e := scene.Events[n-1]
		cycle := tick - tick%bizsim.SceneCycle
		start := cycle + e.Tick
		w.Event = &sceneEffect{Number: n, Start: start, Until: start + int64(e.Duration), Percent: e.Percent}
		if e.Parent != 0 {
			parent := scene.Events[e.Parent-1]
			origin := cycle + parent.Tick
			w.Event.Parent = &sceneCause{Number: e.Parent, Group: parent.Group, Start: origin, Flow: scene.At(parent.Group, origin)}
		}
	}
	return w
}

// RenderSceneQuery preserves catalog paths, language selection, the original
// Git array and all historical fulfillment selectors. Only compiled rules
// can change business fields. Original snapshot.as_of dates the source.
func RenderSceneQuery(item Service, lang, raw string, scene bizsim.Scene, now time.Time) (string, error) {
	base, err := RenderQuery(item, lang, raw)
	if err != nil || base == "null" || item.Group == "fulfillment" || scene.Version == 0 || scene.Validate() != nil || now.Unix() < scene.StartUnix {
		return base, err
	}
	group := SceneGroup(item)
	window := windowAt(scene, group, scene.Tick(now))
	var payload any
	if err := json.Unmarshal([]byte(base), &payload); err != nil {
		return "", err
	}
	add := func(row map[string]any) {
		w := window
		w.Projected = projectScene(item, row, scene, w.Tick, group, w.Flow)
		row["simulation"] = w
	}
	switch body := payload.(type) {
	case []any:
		for _, it := range body {
			if row, ok := it.(map[string]any); ok {
				add(row)
			}
		}
	case map[string]any:
		add(body)
	default:
		return base, nil
	}
	data, err := json.Marshal(payload)
	return string(data), err
}
