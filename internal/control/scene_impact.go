package control

import (
	"database/sql"
	"net/http"
	"net/url"
	"strconv"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/bizsim"
)

type scenePreference struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

type sceneSample struct {
	Version       int               `json:"version"`
	Variant       int               `json:"variant"`
	ReviewPercent int               `json:"review_percent"`
	Review        bool              `json:"review"`
	Quantity      int               `json:"quantity"`
	State         string            `json:"state"`
	Preferences   []scenePreference `json:"preferences"`
}

// Admit only catalog creation fields, never IDs or data from saved records.
func sampleScene(s bizsim.Scene, p bizsim.Recipe, tick int64) (sceneSample, bool) {
	row, ok := s.SampleIntake(p.Resource, tick)
	if !ok {
		return sceneSample{}, false
	}
	out := sceneSample{
		Version: s.Version, Review: row.State == "intake_review", Quantity: row.Quantity,
		State: p.States[row.State], Preferences: []scenePreference{},
	}
	for _, g := range s.Industries {
		if g.Group == p.SceneGroup {
			out.Variant, out.ReviewPercent = g.Variant, g.ReviewPercent
		}
	}
	for _, step := range p.Steps {
		if step.Action == "create" {
			for _, f := range step.Fields {
				if value, exists := row.Fields[f.Key]; exists {
					out.Preferences = append(out.Preferences, scenePreference{Label: f.Label, Value: value})
				}
			}
			break
		}
	}
	return out, true
}

// Compare the same resource and tick under two authenticated plans. No model
// call, workspace, clock mutation or preflight is involved.
func (s *Server) sceneImpact(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	base, e1 := strconv.Atoi(q.Get("base"))
	version, e2 := strconv.Atoi(q.Get("version"))
	tick, e3 := strconv.ParseInt(q.Get("tick"), 10, 64)
	if err != nil || len(q) != 5 || e1 != nil || e2 != nil || e3 != nil || base < 0 || version < 1 || tick < 0 || tick > 10000000 || q.Get("resource") == "" {
		api.Error(w, 400, "invalid_query")
		return
	}
	for _, values := range q {
		if len(values) != 1 {
			api.Error(w, 400, "invalid_query")
			return
		}
	}
	p, ok := bizsim.Profile(q.Get("resource"))
	if !ok {
		api.Error(w, 422, "invalid_input")
		return
	}
	ctx := r.Context()
	plans := map[int]bizsim.Scene{0: {}}
	err = s.Store.Read(ctx, func(tx *sql.Tx) error {
		st, err := s.sceneStateTx(ctx, tx)
		if err != nil {
			return err
		}
		if st.Active != nil {
			plans[st.Active.Version] = *st.Active
		}
		history, err := s.sceneHistory(ctx, tx)
		if err != nil {
			return err
		}
		for _, v := range history {
			plans[v.Scene.Version] = v.Scene
		}
		return nil
	})
	if err != nil {
		s.storageError(w, err)
		return
	}
	before, ok1 := plans[base]
	after, ok2 := plans[version]
	if !ok1 || !ok2 {
		api.Error(w, 404, "scene_not_found")
		return
	}
	a, ok1 := sampleScene(before, p, tick)
	b, ok2 := sampleScene(after, p, tick)
	if !ok1 || !ok2 {
		api.Error(w, 422, "sample_unavailable")
		return
	}
	api.JSON(w, 200, map[string]any{"resource": p.Resource, "tick": tick, "group": p.SceneGroup, "base": a, "candidate": b})
}
