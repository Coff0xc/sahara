package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/swarm"
	"github.com/google/uuid"
)

const (
	sceneReadRoute     = "GET /api/v1/scenes"
	sceneWriteRoute    = "PUT /api/v1/scenes"
	sceneGenerateRoute = "POST /api/v1/scenes/generate"
)

var errSceneConflict = errors.New("scene revision conflict")

type sceneVersion struct {
	Scene          bizsim.Scene      `json:"scene"`
	Model          string            `json:"model"`
	CallID         string            `json:"call_id"`
	GeneratedAt    int64             `json:"generated_at"`
	Automatic      bool              `json:"automatic"`
	BasedOnVersion int               `json:"based_on_version"`
	Parents        []int             `json:"parents"`
	ObservedHour   map[string][3]int `json:"observed_hour"`
	CommittedHour  map[string][3]int `json:"committed_hour"`
	ReviewHour     map[string][3]int `json:"review_hour"`
}

type sceneAttempt struct {
	Reason     string          `json:"reason"`
	At         int64           `json:"at"`
	ElapsedMS  int64           `json:"elapsed_ms"`
	Model      string          `json:"model"`
	CallID     string          `json:"call_id"`
	Automatic  bool            `json:"automatic"`
	Reserved   bool            `json:"reserved"`
	UsageState string          `json:"usage_state"`
	Usage      *llm.TokenUsage `json:"usage,omitempty"`
	Price      string          `json:"price,omitempty"`
}

type sceneState struct {
	Revision             int           `json:"revision"`
	DistributionRevision int           `json:"distribution_revision"`
	RefreshMinutes       int           `json:"refresh_minutes"`
	NextRefreshAt        int64         `json:"next_refresh_at"`
	Active               *bizsim.Scene `json:"active"`
	LastAttempt          sceneAttempt  `json:"last_attempt"`
}

type sceneStatus struct {
	sceneState
	History          []sceneVersion          `json:"history"`
	Configured       bool                    `json:"configured"`
	Busy             bool                    `json:"busy"`
	BusySince        int64                   `json:"busy_since"`
	TimeoutSeconds   float64                 `json:"timeout_seconds"`
	CommittedHour    map[string][3]int       `json:"committed_hour"`
	ReviewHour       map[string][3]int       `json:"review_hour"`
	Service          llm.ReviewServiceStatus `json:"service"`
	ActiveAgeSeconds int64                   `json:"active_age_seconds"`
	UsingPrevious    bool                    `json:"using_previous"`
	CurrentTick      int64                   `json:"current_tick"`
	Pulses           map[string]bizsim.Pulse `json:"pulses"`
	Deployed         map[string]int          `json:"deployed"`
	DailyLimit       int                     `json:"daily_limit"`
	DailyUsed        int                     `json:"daily_used"`
}

func (s *Server) sceneStateTx(ctx context.Context, tx *sql.Tx) (sceneState, error) {
	rows, err := s.Store.SceneReceipts(ctx, tx, false)
	if err != nil || len(rows) == 0 {
		return sceneState{}, err
	}
	var row struct {
		State sceneState `json:"state"`
	}
	if err = json.Unmarshal(rows[0], &row); err != nil {
		return sceneState{}, err
	}
	if row.State.Active != nil {
		if err = row.State.Active.Validate(); err != nil {
			return sceneState{}, err
		}
	}
	return row.State, nil
}

func (s *Server) readSceneState(ctx context.Context) (st sceneState, err error) {
	err = s.Store.Read(ctx, func(tx *sql.Tx) error {
		var e error
		st, e = s.sceneStateTx(ctx, tx)
		return e
	})
	return
}

// The distribution revision changes only on publication or withdrawal.
// An unpublished preview must not reset the probes' simulation clocks.
func (s *Server) distributedScene(ctx context.Context) (bizsim.Scene, int, error) {
	st, err := s.readSceneState(ctx)
	if err != nil || st.Active == nil {
		return bizsim.Scene{}, st.DistributionRevision, err
	}
	// A site policy excludes scene management. Withdraw any pre-policy
	// activation using a newer watermark so probes cannot ignore the stop.
	if s.Config.EnterprisePolicyFile != "" {
		return bizsim.Scene{}, st.Revision + 1, nil
	}
	return *st.Active, st.DistributionRevision, nil
}

func (s *Server) sceneHistory(ctx context.Context, tx *sql.Tx) ([]sceneVersion, error) {
	rows, err := s.Store.SceneReceipts(ctx, tx, true)
	if err != nil {
		return nil, err
	}
	history := make([]sceneVersion, 0, len(rows))
	for _, raw := range rows {
		var row struct {
			Plan sceneVersion `json:"plan"`
		}
		if err := json.Unmarshal(raw, &row); err != nil {
			return nil, err
		}
		if err := row.Plan.Scene.Validate(); err != nil {
			return nil, err
		}
		history = append(history, row.Plan)
	}
	return history, nil
}

func (s *Server) sceneDeployment() map[string]int {
	counts := map[string]int{"manufacturing": 0, "logistics": 0, "hospitality": 0, "support": 0, "commerce": 0, "operations": 0}
	s.swarm.mu.RLock()
	cards := s.swarm.current.Cards
	s.swarm.mu.RUnlock()
	for _, card := range cards {
		for _, id := range card.Services {
			if item, ok := swarm.Lookup(id); ok {
				group := swarm.SceneGroup(item)
				if _, eligible := counts[group]; eligible {
					counts[group]++
				}
			}
		}
	}
	return counts
}

func (s *Server) sceneStatus(ctx context.Context, now time.Time) (sceneStatus, error) {
	started := s.sceneBusySince.Load()
	out := sceneStatus{Configured: llm.ReviewConfigured(s.Config), Busy: started != 0, BusySince: started,
		TimeoutSeconds: s.Config.ReviewCallTimeout().Seconds(), Service: s.reviewer.service.Status(),
		DailyLimit: reviewLimit, Deployed: s.sceneDeployment(), Pulses: map[string]bizsim.Pulse{}}
	err := s.Store.Read(ctx, func(tx *sql.Tx) error {
		var err error
		if out.sceneState, err = s.sceneStateTx(ctx, tx); err != nil {
			return err
		}
		if out.History, err = s.sceneHistory(ctx, tx); err != nil {
			return err
		}
		if out.CommittedHour, out.ReviewHour, err = sceneConfirmed(ctx, tx, now); err != nil {
			return err
		}
		out.DailyUsed, err = store.ReviewCallsToday(ctx, tx, now.UTC().Format(time.DateOnly))
		return err
	})
	if err != nil {
		return sceneStatus{}, err
	}
	if a := out.Active; a != nil {
		out.CurrentTick = a.Tick(now)
		out.ActiveAgeSeconds = max(int64(0), now.Unix()-a.StartUnix)
		out.UsingPrevious = out.LastAttempt.Reason != "" && out.LastAttempt.Reason != "accepted"
		for _, g := range a.Industries {
			out.Pulses[g.Group] = a.At(g.Group, out.CurrentTick)
		}
	}
	return out, nil
}

// The version is selected from signed history, never client-provided content.
func (s *Server) setScene(ctx context.Context, revision, version, minutes int, now time.Time) error {
	return s.Store.Write(ctx, func(tx *sql.Tx) error {
		st, err := s.sceneStateTx(ctx, tx)
		if err != nil {
			return err
		}
		if st.Revision != revision {
			return errSceneConflict
		}
		if version == 0 {
			st.Active = nil
		} else if st.Active == nil || st.Active.Version != version {
			history, err := s.sceneHistory(ctx, tx)
			if err != nil {
				return err
			}
			var selected *bizsim.Scene
			for _, v := range history {
				if v.Scene.Version == version {
					selected = &v.Scene
					break
				}
			}
			if selected == nil {
				return errSceneConflict
			}
			st.Active = selected
		}
		st.Revision++
		st.DistributionRevision = st.Revision
		st.RefreshMinutes = minutes
		st.schedule(now)
		return s.Store.Audit(ctx, tx, "scene_state", map[string]any{"state": st, "change": "operator"})
	})
}

func (st *sceneState) schedule(now time.Time) {
	st.NextRefreshAt = 0
	if st.Active != nil && st.RefreshMinutes > 0 {
		st.NextRefreshAt = now.Unix() + int64(st.RefreshMinutes)*60
	}
}

func (s *Server) scenes(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" {
		if r.Method == http.MethodGet && r.URL.Query().Get("view") == "impact" {
			s.sceneImpact(w, r)
			return
		}
		api.Error(w, 400, "invalid_query")
		return
	}
	ctx := r.Context()
	var err error
	switch r.Method {
	case http.MethodPost:
		var req struct {
			Revision  *int   `json:"revision"`
			RequestID string `json:"request_id"`
		}
		if !api.DecodeJSON(w, r, &req, 512) {
			return
		}
		id, e := uuid.Parse(req.RequestID)
		if e != nil || id == uuid.Nil || id.String() != req.RequestID || req.Revision == nil || *req.Revision < 0 {
			api.Error(w, 422, "invalid_input")
			return
		}
		var reason string
		reason, err = s.generateScene(ctx, *req.Revision, req.RequestID, 0, time.Now())
		if err == nil && reason != "" {
			status := 503
			switch reason {
			case "invalid_input":
				status = 422
			case "duplicate_request":
				status = 409
			case "busy", "budget_exceeded", "daily_limit":
				status = 429
			case "invalid_response", "provider_rejected":
				status = 502
			case "timeout":
				status = 504
			}
			api.Error(w, status, reason)
			return
		}
	case http.MethodPut:
		var req struct {
			Revision       *int `json:"revision"`
			Version        *int `json:"version"`
			RefreshMinutes int  `json:"refresh_minutes"`
		}
		if !api.DecodeJSON(w, r, &req, 512) {
			return
		}
		if req.Revision == nil || *req.Revision < 0 || req.Version == nil || *req.Version < 0 ||
			req.RefreshMinutes != 0 && (*req.Version == 0 || req.RefreshMinutes < 60 || req.RefreshMinutes > 1440) {
			api.Error(w, 422, "invalid_input")
			return
		}
		err = s.setScene(ctx, *req.Revision, *req.Version, req.RefreshMinutes, time.Now())
	case http.MethodGet:
	default:
		api.Error(w, 405, "method_not_allowed")
		return
	}
	if errors.Is(err, errSceneConflict) {
		api.Error(w, 409, "scene_conflict")
		return
	}
	if err != nil {
		s.storageError(w, err)
		return
	}
	out, err := s.sceneStatus(ctx, time.Now())
	if err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, out)
}
