package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Coff0xc/sahara/internal/agentmark"
	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/internal/store"
)

type learningConfig struct {
	Enabled bool `json:"enabled"`
	AI      bool `json:"ai"`
	Minutes int  `json:"minutes"`
}

func (c learningConfig) valid() bool { return slices.Contains([]int{5, 15, 60, 360, 1440}, c.Minutes) }

type learningState struct {
	Version   int             `json:"version"`
	Config    learningConfig  `json:"config"`
	Last      int64           `json:"last"`
	Next      int64           `json:"next"`
	Outcome   string          `json:"outcome"`
	Events    int             `json:"events"`
	Sessions  int             `json:"sessions"`
	Nodes     int             `json:"nodes"`
	Protocols int             `json:"protocols"`
	Screened  bool            `json:"screened"`
	Study     agentmark.Study `json:"study"`
}
type learningWorker struct {
	state atomic.Pointer[learningState]
	mu    sync.Mutex
	busy  atomic.Bool
}
type chainPoint struct {
	Event   string  `json:"event"`
	Session string  `json:"session"`
	Node    string  `json:"node"`
	Seq     int     `json:"seq"`
	At      float64 `json:"at"`
}
type chainExample struct {
	Pattern string       `json:"pattern"`
	Points  []chainPoint `json:"points"`
}
type learningView struct {
	learningState
	Busy     bool           `json:"busy"`
	Matches  int            `json:"matches"`
	Examples []chainExample `json:"examples"`
}

func (s *Server) initLearning(ctx context.Context) error {
	state := learningState{Config: learningConfig{Minutes: 15}, Outcome: "initial"}
	var exists bool
	if err := s.Store.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='chain_study')").Scan(&exists); err != nil {
		return err
	}
	if exists {
		var raw []byte
		if err := s.Store.DB.QueryRowContext(ctx, "SELECT state FROM chain_study WHERE id=1").Scan(&raw); err != nil {
			return err
		}
		if json.Unmarshal(raw, &state) != nil || !state.Config.valid() || len(state.Study.Patterns) > agentmark.MaxPatterns {
			return agentmark.ErrFormat
		}
	}
	s.learner.state.Store(&state)
	return nil
}

// Separate derived data from immutable event records. Pruning any member
// invalidates the entire occurrence, including its label on other sessions.
const learningSchema = `CREATE TABLE IF NOT EXISTS chain_study(id INTEGER PRIMARY KEY CHECK(id=1),state BLOB NOT NULL);
 CREATE TABLE IF NOT EXISTS chain_hits(pattern TEXT NOT NULL,
 a TEXT NOT NULL REFERENCES events(id) ON DELETE CASCADE,b TEXT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
 c TEXT NOT NULL REFERENCES events(id) ON DELETE CASCADE,d TEXT REFERENCES events(id) ON DELETE CASCADE,
 e TEXT REFERENCES events(id) ON DELETE CASCADE);
 CREATE INDEX IF NOT EXISTS chain_a ON chain_hits(a);
 CREATE INDEX IF NOT EXISTS chain_b ON chain_hits(b);
 CREATE INDEX IF NOT EXISTS chain_c ON chain_hits(c);
 CREATE INDEX IF NOT EXISTS chain_d ON chain_hits(d);
 CREATE INDEX IF NOT EXISTS chain_e ON chain_hits(e);`

func (s *Server) saveLearning(ctx context.Context, st learningState, action string, matches []agentmark.Match, replace bool) error {
	s.learner.mu.Lock()
	defer s.learner.mu.Unlock()
	if s.learner.state.Load().Version != st.Version {
		return errReviewVersion
	}
	st.Version++
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	err = s.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, learningSchema); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO chain_study VALUES(1,?)", raw); err != nil {
			return err
		}
		if replace {
			if _, err := tx.ExecContext(ctx, "DELETE FROM chain_hits"); err != nil {
				return err
			}
			insert, err := tx.PrepareContext(ctx, "INSERT INTO chain_hits VALUES(?,?,?,?,?,?)")
			if err != nil {
				return err
			}
			defer insert.Close()
			for _, m := range matches {
				args := make([]any, 6)
				args[0] = m.Pattern
				for j, id := range m.Events {
					args[j+1] = id
				}
				if _, err := insert.ExecContext(ctx, args...); err != nil {
					return err
				}
			}
		}
		return s.Store.Audit(ctx, tx, "chain_learning_updated", map[string]any{"operation": action, "version": st.Version, "config": st.Config, "outcome": st.Outcome, "events": st.Events, "patterns": len(st.Study.Patterns), "screened": st.Screened})
	})
	if err == nil {
		s.learner.state.Store(&st)
	}
	return err
}

const historyLimit = 100000

func (s *Server) history(ctx context.Context) ([]agentmark.Observation, bool, error) {
	// Receipt order, with authenticated evidence only. Do not read sealed payloads.
	rows, err := s.Store.DB.QueryContext(ctx, `WITH recent AS (
 SELECT e.id,e.session_id,e.seq,e.created,e.target,e.signals,s.transport,v.node_id,v.source_ref
 FROM events e JOIN event_evidence v ON v.event_id=e.id JOIN sessions s ON s.id=e.session_id
 JOIN nodes n ON n.id=v.node_id AND n.revoked=0
 WHERE length(v.source_ref)=32 AND NOT EXISTS(SELECT 1 FROM source_rules r WHERE r.source_ref=v.source_ref AND r.revoked=0 AND r.expires_at>?)
 ORDER BY e.created DESC,e.id DESC LIMIT ?)
 SELECT e.*,coalesce(l.credential_id||':'||l.placement_id||':'||l.correlation_key,''),coalesce(l.relation,'')
 FROM recent e LEFT JOIN credential_links l ON l.event_id=e.id AND l.scheme='derived_v1'
 AND l.credential_id<>'' AND l.placement_id<>'' AND l.correlation_key<>''
 AND NOT EXISTS(SELECT 1 FROM credential_gaps g WHERE g.credential_id=l.credential_id)
 ORDER BY e.created,e.id,l.relation`, time.Now().Unix(), historyLimit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []agentmark.Observation
	for rows.Next() {
		var o agentmark.Observation
		var raw, binding, relation string
		if err := rows.Scan(&o.ID, &o.Session, &o.Seq, &o.At, &o.Target, &raw, &o.Protocol, &o.Node, &o.Source, &binding, &relation); err != nil {
			return nil, false, err
		}
		if !store.ValidSourceRef(o.Source) {
			continue
		}
		if len(out) == 0 || out[len(out)-1].ID != o.ID {
			if err := json.Unmarshal([]byte(raw), &o.Signals); err != nil {
				return nil, false, err
			}
			out = append(out, o)
		}
		if binding != "" {
			item := &out[len(out)-1]
			if !slices.ContainsFunc(item.Bindings, func(b agentmark.Binding) bool { return b.Key == binding }) {
				item.Bindings = append(item.Bindings, agentmark.Binding{Key: binding, Generated: relation == "generated"})
			}
		}
	}
	if len(out) > historyLimit {
		return out[1:], true, rows.Err()
	}
	return out, false, rows.Err()
}

func (s *Server) screenLocal(ctx context.Context, fn func(llm.AdviceConfig) ([]bool, error)) ([]bool, error) {
	if !s.reviewer.inModel.CompareAndSwap(false, true) {
		return nil, errors.New("model busy")
	}
	defer s.reviewer.inModel.Store(false)
	allowed, err := s.reserveModel(ctx, 0, 0)
	if err != nil || !allowed {
		return nil, errors.New("model budget")
	}
	return fn(llm.AdviceConfig{Endpoint: s.Config.ReviewURL, Model: s.Config.ReviewModel, Timeout: 6 * time.Second})
}

func (s *Server) learn(ctx context.Context, st learningState, op string) error {
	if !s.learner.busy.CompareAndSwap(false, true) {
		return errReviewVersion
	}
	defer s.learner.busy.Store(false)
	if s.learner.state.Load().Version != st.Version {
		return errReviewVersion
	}
	run, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	history, limited, err := s.history(run)
	if err != nil {
		return err
	}
	study, hits := agentmark.Mine(history)
	study.Limited = study.Limited || limited
	st.Last = time.Now().Unix()
	if st.Config.Enabled {
		st.Next = st.Last + int64(st.Config.Minutes)*60
	}
	if st.Config.AI && len(study.Patterns) > 0 {
		if s.learner.state.Load().Version != st.Version {
			return errReviewVersion
		}
		keep, err := s.screenLocal(run, func(cfg llm.AdviceConfig) ([]bool, error) { return llm.ScreenPatterns(run, cfg, study.Patterns) })
		if err != nil {
			st.Outcome = "model_unavailable"
			return s.saveLearning(ctx, st, op, nil, false)
		}
		rejected := map[string]bool{}
		for i, p := range study.Patterns {
			if !keep[i] {
				rejected[p.ID] = true
			}
		}
		study.Held = len(rejected)
		study.Patterns = slices.DeleteFunc(study.Patterns, func(p agentmark.Pattern) bool { return rejected[p.ID] })
		hits = slices.DeleteFunc(hits, func(h agentmark.Match) bool { return rejected[h.Pattern] })
	}
	sessions, nodes, protocols := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, o := range history {
		sessions[o.Session] = true
		nodes[o.Node] = true
		protocols[o.Protocol] = true
	}
	st.Events, st.Sessions, st.Nodes, st.Protocols = len(history), len(sessions), len(nodes), len(protocols)
	st.Study = study
	st.Screened = st.Config.AI && len(study.Patterns)+study.Held > 0
	st.Outcome = "complete"
	if err := run.Err(); err != nil {
		return err
	}
	return s.saveLearning(ctx, st, op, hits, true)
}

func (s *Server) learningLoop(ctx context.Context, done chan<- struct{}) {
	defer close(done)
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		if st := s.learner.state.Load(); st != nil && st.Config.Enabled && st.Next <= time.Now().Unix() {
			if err := s.learn(ctx, *st, "scheduled"); err != nil && ctx.Err() == nil && !errors.Is(err, errReviewVersion) {
				failed := *st
				failed.Outcome = "failed"
				failed.Next = time.Now().Unix() + 300
				_ = s.saveLearning(ctx, failed, "failed", nil, false)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) changeLearning(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Expected   int                 `json:"expected"`
		Action     string              `json:"action"`
		Confirm    bool                `json:"confirm"`
		Config     *learningConfig     `json:"config"`
		Validation *learningValidation `json:"validation"`
	}
	if !api.DecodeJSON(w, r, &in, 512<<10) {
		return
	}
	st := *s.learner.state.Load()
	if !in.Confirm || (in.Action == "configure") != (in.Config != nil) || (in.Action == "validate") != (in.Validation != nil) {
		api.Error(w, 422, "invalid_learning_action")
		return
	}
	if st.Version != in.Expected {
		api.Error(w, 409, "learning_conflict")
		return
	}
	var err error
	switch in.Action {
	case "validate":
		s.validateLearning(w, r, *in.Validation)
		return
	case "configure":
		if !in.Config.valid() || in.Config.AI && (s.Config.ReviewModel == "" || s.Config.ReviewURL == "") {
			api.Error(w, 422, "invalid_learning_options")
			return
		}
		st.Config = *in.Config
		st.Next = 0
		if st.Config.Enabled {
			st.Next = max(time.Now().Unix(), st.Last+60)
		}
		err = s.saveLearning(r.Context(), st, in.Action, nil, false)
	case "scan":
		if time.Now().Unix()-st.Last < 60 {
			api.Error(w, 429, "learning_cooldown")
			return
		}
		err = s.learn(r.Context(), st, in.Action)
	case "clear":
		st = learningState{Version: st.Version, Config: learningConfig{Minutes: st.Config.Minutes}, Outcome: "cleared"}
		err = s.saveLearning(r.Context(), st, in.Action, nil, true)
	default:
		api.Error(w, 422, "invalid_learning_action")
		return
	}
	if errors.Is(err, errReviewVersion) {
		api.Error(w, 409, "learning_conflict")
		return
	}
	if err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, map[string]any{"ok": true})
}

// Return the latest retained example per pattern, or one per matching
// session and pattern. A new exclusion or revocation hides the entire hit.
func (s *Server) learningResults(ctx context.Context, items []map[string]any) (learningView, error) {
	st := s.learner.state.Load()
	if st == nil {
		return learningView{}, nil
	}
	view := learningView{learningState: *st, Busy: s.learner.busy.Load()}
	if len(st.Study.Patterns) == 0 {
		return view, nil
	}
	rows, err := s.Store.DB.QueryContext(ctx, `SELECT h.rowid,h.pattern,e.id,e.session_id,v.node_id,e.seq,e.created,
 n.revoked=0 AND NOT EXISTS(SELECT 1 FROM source_rules r WHERE r.source_ref=v.source_ref AND r.revoked=0 AND r.expires_at>?)
 FROM chain_hits h CROSS JOIN events e ON e.id IN (h.a,h.b,h.c,h.d,h.e)
 JOIN event_evidence v ON v.event_id=e.id JOIN nodes n ON n.id=v.node_id
 ORDER BY h.rowid DESC,e.created`, time.Now().Unix())
	if err != nil {
		return view, err
	}
	defer rows.Close()
	byID := map[string]agentmark.Pattern{}
	for _, p := range st.Study.Patterns {
		byID[p.ID] = p
	}
	wanted := map[string]map[string]any{}
	for _, item := range items {
		if id, ok := item["id"].(string); ok {
			wanted[id] = item
		}
	}
	var last int64
	var example chainExample
	seen := map[string]bool{}
	for rows.Next() {
		var id int64
		var pattern string
		var pt chainPoint
		var ok bool
		if err := rows.Scan(&id, &pattern, &pt.Event, &pt.Session, &pt.Node, &pt.Seq, &pt.At, &ok); err != nil {
			return view, err
		}
		if id != last {
			example = chainExample{Pattern: pattern}
			last = id
		}
		if !ok {
			continue
		}
		example.Points = append(example.Points, pt)
		p, ok := byID[pattern]
		if !ok || len(example.Points) != len(p.Steps) {
			continue
		}
		view.Matches++
		if !seen[pattern] {
			view.Examples = append(view.Examples, example)
			seen[pattern] = true
		}
		for _, point := range example.Points {
			session := point.Session
			row := wanted[session]
			if row == nil || seen[session+pattern] {
				continue
			}
			seen[session+pattern] = true
			marks, _ := row["learned"].([]map[string]any)
			row["learned"] = append(marks, map[string]any{"pattern": p, "points": example.Points})
		}
	}
	return view, rows.Err()
}
