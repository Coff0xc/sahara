package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Coff0xc/sahara/internal/agentmark"
	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/llm"
)

type libraryConfig struct {
	Discover bool `json:"discover"`
	Enabled  bool `json:"enabled"`
	Hours    int  `json:"hours"`
	AI       bool `json:"ai"`
}
type libraryRevision struct {
	Discovery *agentmark.Discovery `json:"discovery,omitempty"`
	Program   agentmark.Program    `json:"program"`
	Crowd     string               `json:"crowd"`
	Community string               `json:"community"`
	Screened  bool                 `json:"screened"`
	Created   int64                `json:"created"`
}
type libraryState struct {
	Version  int              `json:"version"`
	Config   libraryConfig    `json:"config"`
	Current  libraryRevision  `json:"current"`
	Previous *libraryRevision `json:"previous,omitempty"`
	Known    []string         `json:"known"`
	Last     int64            `json:"last"`
	Next     int64            `json:"next"`
	Outcome  string           `json:"outcome"`
	Stats    agentmark.Stats  `json:"stats"`
}
type indicatorLibrary struct {
	// Immutable snapshots permit concurrent observation and heartbeat reads.
	state  atomic.Pointer[libraryState]
	busy   atomic.Bool
	mu     sync.Mutex
	client *http.Client
}

func (c libraryConfig) valid() bool { return slices.Contains([]int{6, 12, 24, 72, 168}, c.Hours) }
func (s *Server) initLibrary(ctx context.Context) error {
	st := libraryState{Config: libraryConfig{Hours: 24}, Current: libraryRevision{Program: agentmark.Initial()}, Outcome: "initial"}
	s.library.client = &http.Client{Transport: &http.Transport{IdleConnTimeout: 12 * time.Second, MaxIdleConnsPerHost: 3}, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var exists bool
	if err := s.Store.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='indicator_library')").Scan(&exists); err != nil {
		return err
	}
	if exists {
		var raw []byte
		if err := s.Store.DB.QueryRowContext(ctx, "SELECT state FROM indicator_library WHERE id=1").Scan(&raw); err != nil {
			return err
		}
		st = libraryState{}
		if json.Unmarshal(raw, &st) != nil || !st.Config.valid() || !st.Current.Program.Valid() || st.Previous != nil && !st.Previous.Program.Valid() || len(st.Known) > 2048 {
			return agentmark.ErrFormat
		}
		for _, code := range st.Known {
			if !agentmark.Dynamic(code) {
				return agentmark.ErrFormat
			}
		}
	}
	st.remember()
	s.library.state.Store(&st)
	return nil
}

func (st *libraryState) remember() {
	st.Known = slices.Clone(st.Known)
	for _, r := range st.Current.Program.Rules {
		if k := r.Code(); agentmark.Dynamic(k) && !slices.Contains(st.Known, k) {
			st.Known = append(st.Known, k)
		}
	}
	slices.Sort(st.Known)
}

func (s *Server) saveLibrary(ctx context.Context, st libraryState, action string) error {
	s.library.mu.Lock()
	defer s.library.mu.Unlock()
	if current := s.library.state.Load(); current == nil || current.Version != st.Version {
		return errReviewVersion
	}
	st.remember()
	if len(st.Known) > 2048 {
		return agentmark.ErrFormat
	}
	st.Version++
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	err = s.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS indicator_library (id INTEGER PRIMARY KEY CHECK(id=1),state BLOB NOT NULL)"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO indicator_library VALUES(1,?)", raw); err != nil {
			return err
		}
		detail := map[string]any{"operation": action, "version": st.Version, "config": st.Config, "status": st.Outcome, "hash": st.Current.Program.Hash, "rules": len(st.Current.Program.Rules), "stats": st.Stats}
		if d := st.Current.Discovery; d != nil {
			detail["checked_repositories"] = d.Inspected
			detail["confirmed"] = len(d.Proofs)
			detail["pending"] = d.Pending
		}
		return s.Store.Audit(ctx, tx, "indicator_library_updated", detail)
	})
	if err == nil {
		s.library.state.Store(&st)
	}
	return err
}

func (s *Server) libraryStatus() any {
	v := s.library.state.Load()
	if v == nil {
		return nil
	}
	families := map[string]bool{}
	for _, code := range agentmark.Codes() {
		if f, ok := strings.CutPrefix(code, "agent_ua_"); ok {
			families[f] = true
		}
	}
	for _, r := range v.Current.Program.Rules {
		if r.Family != "unknown" {
			families[r.Family] = true
		}
	}
	return map[string]any{"version": v.Version, "config": v.Config, "busy": s.library.busy.Load(), "outcome": v.Outcome, "stats": v.Stats, "last": v.Last, "next": v.Next, "current": v.Current, "rollback": v.Previous != nil, "families": len(families)}
}

func (s *Server) changeLibrary(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Action   string         `json:"action"`
		Expected int            `json:"expected"`
		Confirm  bool           `json:"confirm"`
		Config   *libraryConfig `json:"config"`
	}
	if !api.DecodeJSON(w, r, &input, 2048) {
		return
	}
	st := *s.library.state.Load()
	if !input.Confirm || input.Action != "configure" && input.Config != nil {
		api.Error(w, 422, "invalid_library_action")
		return
	}
	if input.Expected != st.Version {
		api.Error(w, 409, "library_conflict")
		return
	}
	var err error
	switch input.Action {
	case "configure":
		if input.Config == nil || !input.Config.valid() || input.Config.AI && input.Config.Enabled && (s.Config.ReviewURL == "" || s.Config.ReviewModel == "") {
			api.Error(w, 422, "invalid_library_options")
			return
		}
		st.Config = *input.Config
		st.Next = 0
		if st.Config.Enabled {
			st.Next = max(time.Now().Unix(), st.Last+60)
		}
		err = s.saveLibrary(r.Context(), st, input.Action)
	case "rollback":
		if st.Previous == nil {
			api.Error(w, 409, "no_previous_library")
			return
		}
		st.Config.Enabled = false
		st.Next = 0
		st.Current = *st.Previous
		st.Previous = nil
		st.Outcome = "rollback"
		err = s.saveLibrary(r.Context(), st, input.Action)
	case "sync":
		if time.Now().Unix()-st.Last < 60 {
			api.Error(w, 429, "library_cooldown")
			return
		}
		err = s.syncIndicators(r.Context(), st, false)
	default:
		api.Error(w, 422, "invalid_library_action")
		return
	}
	if errors.Is(err, errReviewVersion) {
		api.Error(w, 409, "library_conflict")
		return
	}
	if err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, s.libraryStatus())
}

func (s *Server) libraryLoop(ctx context.Context, done chan<- struct{}) {
	defer close(done)
	timer := time.NewTicker(30 * time.Second)
	defer timer.Stop()
	for {
		if st := s.library.state.Load(); st != nil && st.Config.Enabled && time.Now().Unix() >= st.Next {
			_ = s.syncIndicators(ctx, *st, true)
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

func (s *Server) syncIndicators(ctx context.Context, st libraryState, scheduled bool) error {
	if !s.library.busy.CompareAndSwap(false, true) {
		return errReviewVersion
	}
	defer s.library.busy.Store(false)
	if s.library.state.Load().Version != st.Version {
		return errReviewVersion
	}
	now := time.Now()
	updateCtx, cancel := context.WithTimeout(ctx, 24*time.Second)
	defer cancel()
	rev, stats, result := s.collectIndicators(updateCtx, st, now)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	st.Last = time.Now().Unix()
	st.Stats, st.Outcome = stats, result
	if st.Config.Enabled {
		st.Next = st.Last + int64(st.Config.Hours)*3600
	}
	if result == "updated" {
		old := st.Current
		st.Previous = &old
		st.Current = rev
	} else if result == "unchanged" {
		st.Current.Discovery = rev.Discovery
		st.Current.Crowd, st.Current.Community = rev.Crowd, rev.Community
		st.Current.Screened = rev.Screened
		st.Current.Created = rev.Created
	}
	op := "sync"
	if scheduled {
		op = "scheduled"
	}
	return s.saveLibrary(ctx, st, op)
}

// Paths, branches and hosts are fixed here. Never follow a URL in source
// metadata or a redirect. Pin both CrowdSec files to one commit.
const crowdRepo = "crowdsecurity/hub"
const communityRepo = "ThreatDefence/agentic-attack-detections"

var gitRevision = regexp.MustCompile(`^[0-9a-f]{40}$`)

func (s *Server) publicFile(ctx context.Context, location string, max int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Sahara-Indicator-Sync")
	res, err := s.library.client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.ContentLength > max {
		return "", agentmark.ErrFormat
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil || int64(len(data)) > max || len(data) == 0 {
		return "", agentmark.ErrFormat
	}
	return string(data), nil
}
func (s *Server) publicCommit(ctx context.Context, repo, branch string) string {
	raw, err := s.publicFile(ctx, "https://api.github.com/repos/"+repo+"/git/ref/heads/"+branch, 8192)
	var ref struct {
		Object struct {
			SHA  string
			Type string
		}
	}
	if err != nil || json.Unmarshal([]byte(raw), &ref) != nil || ref.Object.Type != "commit" || !gitRevision.MatchString(ref.Object.SHA) {
		return ""
	}
	return ref.Object.SHA
}

func (s *Server) collectIndicators(ctx context.Context, st libraryState, now time.Time) (libraryRevision, agentmark.Stats, string) {
	rev := libraryRevision{Created: now.Unix(), Screened: st.Config.AI}
	stats := agentmark.Stats{}
	rev.Crowd = s.publicCommit(ctx, crowdRepo, "master")
	rev.Community = s.publicCommit(ctx, communityRepo, "main")
	if rev.Crowd == "" || rev.Community == "" {
		return rev, stats, "unavailable"
	}
	if !st.Config.Discover && st.Current.Discovery == nil && rev.Crowd == st.Current.Crowd && rev.Community == st.Current.Community && st.Current.Screened == rev.Screened && st.Current.Created/86400 == now.Unix()/86400 && (st.Outcome == "updated" || st.Outcome == "unchanged") {
		return rev, st.Stats, "unchanged"
	}
	const raw = "https://raw.githubusercontent.com/"
	path := raw + crowdRepo + "/" + rev.Crowd + "/appsec-rules/crowdsecurity/generic-agentic-pentest-"
	a, err := s.publicFile(ctx, path+"user-agent.yaml", 128<<10)
	if err != nil {
		return rev, stats, "unavailable"
	}
	b, err := s.publicFile(ctx, path+"markers.yaml", 128<<10)
	if err != nil {
		return rev, stats, "unavailable"
	}
	csv, err := s.publicFile(ctx, raw+communityRepo+"/"+rev.Community+"/iocs/indicators.csv", 4<<20)
	if err != nil {
		return rev, stats, "unavailable"
	}
	proposal, stats, err := agentmark.Parse(strings.ReplaceAll(a, "\r\n", "\n"), strings.ReplaceAll(b, "\r\n", "\n"), csv, now)
	if err != nil {
		return rev, stats, "invalid"
	}
	if st.Config.Discover {
		var reason string
		proposal, rev.Discovery, reason = s.discover(ctx, st, now, proposal)
		if reason != "" {
			return rev, stats, reason
		}
	}
	if st.Config.AI {
		if !s.reviewer.inModel.CompareAndSwap(false, true) {
			return rev, stats, "model_unavailable"
		}
		defer s.reviewer.inModel.Store(false)
		var accepted []agentmark.Rule
		for batch := range slices.Chunk(proposal.Rules, 32) {
			if s.library.state.Load().Version != st.Version {
				return rev, stats, "changed"
			}
			allowed, err := s.reserveModel(ctx, 0, 0)
			if err != nil || !allowed {
				return rev, stats, "model_unavailable"
			}
			keep, err := llm.ScreenIndicators(ctx, llm.AdviceConfig{Endpoint: s.Config.ReviewURL, Model: s.Config.ReviewModel, Timeout: 6 * time.Second}, batch)
			if err != nil {
				return rev, stats, "model_unavailable"
			}
			for i, rule := range batch {
				if keep[i] {
					accepted = append(accepted, rule)
				} else {
					stats.Held++
				}
			}
		}
		proposal, err = agentmark.Compile(accepted)
	}
	if err != nil || len(proposal.Rules) == 0 || len(proposal.Rules)*2 < len(st.Current.Program.Rules) {
		return rev, stats, "invalid"
	}
	if !proposal.CheckMatches() {
		return rev, stats, "invalid"
	}
	rev.Program = proposal
	if d := rev.Discovery; d != nil {
		d.Proofs = slices.DeleteFunc(d.Proofs, func(p agentmark.Proof) bool {
			return !slices.ContainsFunc(proposal.Rules, func(r agentmark.Rule) bool { return r.Source == "consensus" && r.Token == p.Token })
		})
	}
	if proposal.Hash == st.Current.Program.Hash {
		return rev, stats, "unchanged"
	}
	return rev, stats, "updated"
}
