package control

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/worldruntime"
)

const simulationRoute = "GET /api/v1/simulation-status"

// Only expose management metadata. Never serialize the full runtime registry,
// local addresses, executable fingerprints, paths or domain documents.
type simulationSample struct {
	ID         string `json:"id"`
	Sequence   int64  `json:"sequence"`
	Generation int64  `json:"generation"`
	Epoch      int64  `json:"epoch"`
	Phase      string `json:"phase"`
	Reason     string `json:"reason"`
	At         int64  `json:"at_ms"`
	Revision   *int64 `json:"revision,omitempty"`
}

type simulationInstance struct {
	ID        string            `json:"id"`
	Resource  string            `json:"resource"`
	World     string            `json:"world"`
	Desired   string            `json:"desired"`
	Priority  int               `json:"priority"`
	Effective string            `json:"effective"`
	Reason    string            `json:"reason"`
	Last      *simulationSample `json:"last,omitempty"`
	Watermark *int64            `json:"watermark,omitempty"`
}

type simulationSnapshot struct {
	State          string               `json:"state"`
	AsOf           int64                `json:"as_of_ms"`
	Freshness      int64                `json:"freshness_ms"`
	ControllerHeld bool                 `json:"controller_held"`
	Epoch          int64                `json:"epoch"`
	Generation     int64                `json:"generation"`
	Expires        int64                `json:"expires_ms"`
	Capacity       int                  `json:"capacity"`
	Instances      []simulationInstance `json:"instances"`
	Transitions    []simulationSample   `json:"transitions"`
	Total          int64                `json:"total"`
	OlderBefore    int64                `json:"older_before"`
}

func simulationObservation(o worldruntime.Observation) simulationSample {
	sample := simulationSample{ID: o.InstanceID, Sequence: o.Sequence, Generation: o.Generation, Epoch: o.Epoch, Phase: o.Phase, Reason: o.Reason, At: o.ObservedAtMS}
	if o.Verification != nil {
		sample.Revision = &o.Verification.Revision
	}
	return sample
}

func summarizeSimulation(view worldruntime.Inspection) simulationSnapshot {
	rt := view.Runtime
	s := simulationSnapshot{State: "idle", AsOf: view.AsOf.UnixMilli(), Freshness: worldruntime.FreshnessLimit.Milliseconds(),
		ControllerHeld: rt.ControllerHeld, Epoch: rt.Registry.Epoch, Instances: []simulationInstance{},
		Transitions: []simulationSample{}, Total: view.Total, OlderBefore: view.OlderBefore}
	for i := len(view.Transitions) - 1; i >= 0; i-- {
		s.Transitions = append(s.Transitions, simulationObservation(view.Transitions[i]))
	}
	if rt.Registry.Plan == nil {
		return s
	}
	plan := rt.Registry.Plan.Plan
	s.Generation, s.Expires, s.Capacity = plan.Generation, plan.ExpiresUnix*1000, plan.MaxRunning
	requested, ready, lost := 0, 0, false
	for _, row := range rt.Instances {
		d := row.Desired
		item := simulationInstance{ID: d.ID, Resource: d.ResourceID, World: d.WorldID, Desired: d.Desired, Priority: d.Priority, Effective: row.Effective, Reason: row.Reason}
		if row.LastObserved != nil {
			last := simulationObservation(*row.LastObserved)
			item.Last = &last
		}
		for _, mark := range rt.Registry.Watermarks {
			if mark.InstanceID == d.ID {
				item.Watermark = &mark.Verification.Revision
			}
		}
		if d.Desired == "running" {
			requested++
			if row.Effective == "ready" {
				ready++
			}
			if row.Reason == "stale-observation" {
				lost = true
			}
		}
		s.Instances = append(s.Instances, item)
	}
	switch {
	case s.Expires <= s.AsOf:
		s.State = "expired"
	case requested == 0:
		s.State = "idle"
	case !s.ControllerHeld && s.Epoch > 0:
		s.State = "offline"
	case !s.ControllerHeld:
		s.State = "unknown"
	case ready == requested:
		s.State = "running"
	case ready == 0 && lost:
		s.State = "offline"
	default:
		s.State = "degraded"
	}
	return s
}

func (s *Server) simulationStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var before int64
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		raw, ok := strings.CutPrefix(r.URL.RawQuery, "before=")
		n, err := strconv.ParseInt(raw, 10, 64)
		if !ok || err != nil || n < 1 || raw != strconv.FormatInt(n, 10) {
			api.Error(w, 422, "validation_failed")
			return
		}
		before = n
	}
	if s.Config.WorldRuntimeRoot == "" {
		api.JSON(w, 200, map[string]string{"state": "disabled"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	view, err := worldruntime.Inspect(ctx, s.Config.WorldRuntimeRoot, before)
	if err != nil {
		api.Error(w, 503, "simulation_unavailable")
		return
	}
	api.JSON(w, 200, summarizeSimulation(view))
}
