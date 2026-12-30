package control

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Coff0xc/sahara/internal/agentmark"
	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

// Rules consume the committed observation stream, never the network request.
// Rule versions fence execution; a pending watermark requires explicit disposition.
type reviewScope = store.ReviewScope
type reviewRule struct {
	Merge         bool        `json:"merge,omitempty"`
	Packet        string      `json:"packet_id,omitempty"`
	PacketVersion int         `json:"packet_version,omitempty"`
	DailyCap      int         `json:"daily_cap,omitempty"`
	Task          string      `json:"task"`
	Enabled       bool        `json:"enabled"`
	Assist        bool        `json:"assist"`
	Triggers      []string    `json:"triggers"`
	Scope         reviewScope `json:"scope"`
	Cooldown      int         `json:"cooldown"`
}
type reviewState struct {
	Slot    int                  `json:"slot"`
	Version int                  `json:"version"`
	Cursor  int64                `json:"cursor"`
	Config  reviewRule           `json:"config"`
	Feed    []llm.ReviewAdvisory `json:"-"`
}
type reviewResult struct {
	Focus string `json:"focus"`
	Count int    `json:"count"`
	llm.ActivityReview
	Session  string `json:"session"`
	Protocol string `json:"protocol"`
	Sample   int    `json:"sample"`
	Retained int    `json:"retained"`
	Steps    int    `json:"steps"`
	Related  int    `json:"related"`
	ReviewEvidence
	manualMaterial []byte
}

type manualReviewMaterial struct {
	Session  string            `json:"session"`
	Protocol string            `json:"protocol"`
	Steps    int               `json:"steps"`
	Sample   int               `json:"sample"`
	Retained int               `json:"retained"`
	Related  int               `json:"related"`
	Evidence ReviewEvidence    `json:"evidence"`
	Events   []llm.ReviewEvent `json:"events"`
}

func marshalManualReviewMaterial(r reviewResult, events []llm.ReviewEvent) ([]byte, error) {
	return canonical.Marshal(manualReviewMaterial{Session: r.Session, Protocol: r.Protocol, Steps: r.Steps, Sample: r.Sample, Retained: r.Retained, Related: r.Related, Evidence: r.ReviewEvidence, Events: events})
}

func (s *Server) readManualReviewMaterial(ctx context.Context, tx *sql.Tx, session string, through int) ([]byte, error) {
	current := reviewResult{Session: session}
	events, err := s.reviewEvidenceTx(ctx, tx, &current, 0, through)
	if errors.Is(err, errReviewMissing) {
		return nil, store.ErrManualReviewIntegrity
	}
	if err != nil {
		return nil, err
	}
	if current.Retained < current.Steps {
		events = append(events, llm.ReviewEvent{})
	}
	return marshalManualReviewMaterial(current, events)
}

type reviewRun struct {
	Sequence int64        `json:"sequence"`
	Version  int          `json:"version"`
	Event    string       `json:"event"`
	Trigger  string       `json:"trigger"`
	Created  int64        `json:"created"`
	Scope    reviewScope  `json:"scope"`
	Result   reviewResult `json:"result"`
}
type reviewWorker struct {
	write     sync.Mutex
	enabled   atomic.Bool
	inModel   atomic.Bool
	service   llm.ReviewService
	slotModel [8]atomic.Bool
	readOnly  reviewLane
	assisted  reviewLane
}

type reviewLane struct {
	enabled atomic.Bool
	busy    atomic.Bool
	last    atomic.Int64
	failed  atomic.Bool
}

type reviewLaneStatus struct {
	Enabled bool  `json:"enabled"`
	Busy    bool  `json:"busy"`
	Last    int64 `json:"last_check"`
	Failed  bool  `json:"failed"`
}

func (l *reviewLane) status() reviewLaneStatus {
	return reviewLaneStatus{Enabled: l.enabled.Load(), Busy: l.busy.Load(), Last: l.last.Load(), Failed: l.failed.Load()}
}

func (w *reviewWorker) lane(assist bool) *reviewLane {
	if assist {
		return &w.assisted
	}
	return &w.readOnly
}

const reviewLimit = 200
const readReviewRuleSlice = time.Second

var errReviewVersion = store.ErrReviewVersion
var errReviewMissing = errors.New("no retained event for this session")

func newReviewState(slot int) reviewState {
	return reviewState{Slot: slot, Config: reviewRule{Assist: true, Triggers: []string{"anomaly", "agent", "workflow"}, Cooldown: 60}}
}

func (s *Server) reviewStates(ctx context.Context) ([]reviewState, error) {
	records, err := s.managementStore().ReviewRules(ctx)
	if err != nil {
		return nil, err
	}
	var states []reviewState
	for _, item := range records {
		st := reviewState{Slot: item.Slot, Version: item.Version, Cursor: item.Cursor}
		if json.Unmarshal(item.Options, &st.Config) != nil || json.Unmarshal(item.Advisories, &st.Feed) != nil || !validReviewRule(st.Config) || st.Version < 1 || st.Cursor < 0 {
			return nil, errors.New("invalid review configuration")
		}
		states = append(states, st)
	}
	return states, nil
}

func reviewAt(states []reviewState, slot int) reviewState {
	for _, st := range states {
		if st.Slot == slot {
			return st
		}
	}
	return newReviewState(slot)
}

func (s *Server) reloadReviews(ctx context.Context) error {
	states, err := s.reviewStates(ctx)
	if err == nil {
		s.reviewer.updateEnabled(states)
		for _, st := range states {
			s.confirmManagement(ctx, "review", st.Slot, st.Version)
		}
	}
	return err
}

func (w *reviewWorker) updateEnabled(states []reviewState) {
	readOnly := slices.ContainsFunc(states, func(st reviewState) bool { return st.Config.Enabled && !st.Config.Assist })
	assisted := slices.ContainsFunc(states, func(st reviewState) bool { return st.Config.Enabled && st.Config.Assist })
	w.readOnly.enabled.Store(readOnly)
	w.assisted.enabled.Store(assisted)
	w.enabled.Store(readOnly || assisted)
}
func validReviewRule(r reviewRule) bool {
	if (r.Packet != "" || r.PacketVersion != 0) && (!validUUID(r.Packet) || r.PacketVersion < 1) {
		return false
	}
	if r.DailyCap < 0 || r.DailyCap > reviewLimit || !slices.Contains([]string{"", "auto", "trace_task", "trace_origin", "check_event_gap", "review_automation", "review_anomaly"}, r.Task) {
		return false
	}
	if !slices.Contains([]int{0, 60, 300, 900}, r.Cooldown) || len(r.Triggers) < 1 || len(r.Triggers) > 6 {
		return false
	}
	for i, k := range r.Triggers {
		if !slices.Contains([]string{"behavior", "framework", "anomaly", "agent", "workflow", "visit"}, k) || slices.Contains(r.Triggers[:i], k) {
			return false
		}
	}
	return r.Scope == (reviewScope{}) || r.Scope.Scenario != "" && r.Scope.Node != "" && r.Scope.Generation > 0 && r.Scope.Revision > 0 && r.Scope.Version > 0
}

func (s *Server) reviewStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	slot, ok := reviewSlot(w, r)
	if !ok {
		return
	}
	states, err := s.reviewStates(ctx)
	st := reviewAt(states, slot)
	if err != nil {
		s.storageError(w, err)
		return
	}
	active, err := s.managementStore().ReviewActive(ctx, st.Config.Scope)
	if err != nil {
		s.storageError(w, err)
		return
	}
	runs := []reviewRun{}
	if st.Version > 0 {
		records, err := s.managementStore().ReviewRecords(ctx, slot)
		if err != nil {
			s.storageError(w, err)
			return
		}
		for _, raw := range records {
			var run reviewRun
			if err = json.Unmarshal(raw, &run); err != nil {
				s.storageError(w, err)
				return
			}
			runs = append(runs, run)
		}
	}
	learning, err := s.learningResults(ctx, nil)
	if err != nil {
		s.storageError(w, err)
		return
	}
	stats, err := s.reviewStats(ctx, st)
	if err != nil {
		s.storageError(w, err)
		return
	}
	citation := ""
	if st.Config.Packet != "" {
		citation, err = s.managementStore().ReviewCitation(ctx, st.Config.Packet, st.Config.PacketVersion)
		if err != nil {
			s.storageError(w, err)
			return
		}
	}
	pending, err := s.pendingReview(ctx, st)
	if err != nil {
		s.storageError(w, err)
		return
	}
	readOnly, assisted := s.reviewer.readOnly.status(), s.reviewer.assisted.status()
	api.JSON(w, 200, map[string]any{"pending": pending, "citation": citation, "rules": states, "stats": stats, "learning": learning, "library": s.libraryStatus(), "rule": st, "runs": runs, "advisories": len(st.Feed), "scope_current": active, "model_configured": llm.ReviewConfigured(s.Config), "last_check": max(readOnly.Last, assisted.Last), "failed": readOnly.Enabled && readOnly.Failed || assisted.Enabled && assisted.Failed, "busy": readOnly.Busy || assisted.Busy, "lanes": map[string]reviewLaneStatus{"read_only": readOnly, "assisted": assisted}, "daily_limit": reviewLimit})
}
func (s *Server) saveReviewRule(w http.ResponseWriter, r *http.Request) {
	slot, ok := reviewSlot(w, r)
	if !ok {
		return
	}
	var input struct {
		Expected int  `json:"expected"`
		Confirm  bool `json:"confirm"`
		Preview  bool `json:"preview"`
		Config   *struct {
			reviewRule
			Assist *bool `json:"assist"`
		} `json:"config"`
		Advisories     *[]llm.ReviewAdvisory `json:"advisories,omitempty"`
		BacklogMode    string                `json:"backlog_mode,omitempty"`
		BacklogReason  string                `json:"backlog_reason,omitempty"`
		BacklogThrough *int64                `json:"backlog_through,omitempty"`
		RetrySequence  int64                 `json:"retry_sequence,omitempty"`
		RetryCallID    string                `json:"retry_call_id,omitempty"`
	}
	if !api.DecodeJSON(w, r, &input, 270<<10) {
		return
	}
	if input.RetrySequence != 0 || input.RetryCallID != "" {
		if !input.Confirm || input.Preview || input.Expected < 1 || input.RetrySequence < 1 || !validUUID(input.RetryCallID) || input.Advisories != nil || input.BacklogMode != "" || input.BacklogReason != "" || input.BacklogThrough != nil || input.Config != nil {
			api.Error(w, 422, "invalid_review_retry")
			return
		}
		err := s.Store.RetryReview(r.Context(), slot, input.Expected, input.RetrySequence, input.RetryCallID)
		if errors.Is(err, errReviewVersion) {
			api.Error(w, 409, "review_conflict")
		} else if err != nil {
			s.storageError(w, err)
		} else {
			api.JSON(w, 200, map[string]int{"version": input.Expected})
		}
		return
	}
	if input.Confirm == input.Preview || input.Expected < 0 || input.Config == nil || !validReviewRule(input.Config.reviewRule) || input.Advisories != nil && llm.ValidateAdvisories(*input.Advisories, time.Now()) != nil {
		api.Error(w, 422, "invalid_review_rule")
		return
	}
	cfg := input.Config.reviewRule
	if input.Config.Assist != nil {
		cfg.Assist = *input.Config.Assist
	} else {
		// Only a new rule defaults to AI. A partial legacy edit must not
		// turn on paid work for an existing local rule.
		states, err := s.reviewStates(r.Context())
		if err != nil {
			s.storageError(w, err)
			return
		}
		cfg.Assist = reviewAt(states, slot).Config.Assist
	}
	if input.Preview {
		s.previewReviewRule(w, r, slot, cfg, input.Advisories)
		return
	}
	s.reviewer.write.Lock()
	defer s.reviewer.write.Unlock()
	ctx := r.Context()
	options, err := json.Marshal(cfg)
	change := store.RuleChange{Slot: slot, Expected: input.Expected, Options: options,
		BacklogMode: input.BacklogMode, BacklogReason: input.BacklogReason, BacklogThrough: input.BacklogThrough}
	if err == nil && input.Advisories != nil {
		change.Advisories, err = json.Marshal(*input.Advisories)
	}
	if err == nil {
		err = s.managementStore().SaveReviewRule(ctx, change)
	}
	if errors.Is(err, errReviewVersion) {
		api.Error(w, 409, "review_conflict")
		return
	}
	if errors.Is(err, store.ErrReviewBacklog) {
		api.Error(w, 409, "review_backlog_disposition_required")
		return
	}
	if err != nil {
		s.storageError(w, err)
		return
	}
	if err = s.reloadReviews(ctx); err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, map[string]int{"version": input.Expected + 1})
}

func (s *Server) reviewModelConfig(slot, dailyCap int, timeout time.Duration) llm.AdviceConfig {
	gate := &s.reviewer.inModel
	if slot > 0 && slot <= len(s.reviewer.slotModel) {
		gate = &s.reviewer.slotModel[slot-1]
	}
	cfg := llm.NewAdviceConfig(s.Config, timeout, &llm.ManagedReviewBudget{Ledger: s.managementStore(), Gate: gate, Service: &s.reviewer.service, Slot: slot, RuleCap: dailyCap, Limit: reviewLimit})
	cfg.RequireAnalysis = slot > 0
	return cfg
}

const manualReviewRoute = "POST /api/v1/sessions/{session_id}/review"

// No model endpoint, raw input, prompt, source address or arbitrary action
// is accepted from the browser. Usage is reserved before leaving the DB.
func (s *Server) reviewAdvice(ctx context.Context, events []llm.ReviewEvent, protocol string, feed []llm.ReviewAdvisory, assist bool, slot, dailyCap int) (llm.ActivityReview, error) {
	var cfg llm.AdviceConfig
	if assist && llm.ReviewConfigured(s.Config) {
		cfg = s.reviewModelConfig(slot, dailyCap, s.Config.ReviewCallTimeout())
	}
	start := time.Now()
	result, err := llm.ReviewActivity(ctx, events, protocol, feed, cfg)
	result.ElapsedMS = time.Since(start).Milliseconds()
	return result, err
}

func (s *Server) reviewSession(ctx context.Context, id string, through int, feed []llm.ReviewAdvisory, assist bool, task string, slot, dailyCap int) (reviewResult, error) {
	return s.reviewSessionWithStart(ctx, id, through, feed, assist, task, slot, dailyCap, nil)
}

func (s *Server) reviewSessionWithStart(ctx context.Context, id string, through int, feed []llm.ReviewAdvisory, assist bool, task string, slot, dailyCap int, start func(reviewResult) error) (reviewResult, error) {
	var result reviewResult
	result.Session = id
	events, err := s.reviewEvidence(ctx, &result, through)
	if err != nil {
		return result, err
	}
	if result.Retained < result.Steps {
		events = append(events, llm.ReviewEvent{})
	}
	if slot == 0 {
		result.manualMaterial, err = marshalManualReviewMaterial(result, events)
		if err != nil {
			return result, err
		}
	}
	if start != nil {
		if err := start(result); err != nil {
			return result, err
		}
	}
	traceFirst := result.Continuity != "unknown" || len(result.TaskGaps) > 0
	// Scheduled analysis is independent of the operator's chosen focus.
	// Preserve manual/local trace behavior and the bounded task allowlist.
	if slot == 0 {
		assist = assist && !traceFirst && (task == "" || task == "auto")
	} else if assist && len(result.Handoffs) > 0 {
		// Use only edges verified at the trigger's cutoff. No task ID or
		// neighboring session material is added to the model sample.
		for i := range events {
			for _, edge := range result.Handoffs {
				if events[i].ID != "" && (events[i].ID == edge.Origin || events[i].ID == edge.Destination) {
					events[i].Signals = append(events[i].Signals, "verified_handoff")
					break
				}
			}
		}
	}
	result.ActivityReview, err = s.reviewAdvice(ctx, events, result.Protocol, feed, assist, slot, dailyCap)
	if err != nil {
		return result, err
	}
	// The selected task can only run a bounded read or an aggregation on
	// the retained sample. A ranking never becomes a command or URL.
	if traceFirst && (slot == 0 || !assist) {
		result.Baseline = "trace_task"
		result.Tasks = append([]string{"trace_task"}, result.Tasks...)
	}
	result.Focus = task
	if task == "" || task == "auto" {
		result.Focus = result.Tasks[0]
		if traceFirst {
			result.Focus = "trace_task"
		}
	}
	switch result.Focus {
	case "trace_task":
		result.Count = len(result.Handoffs)
	case "check_event_gap":
		result.Count = max(0, result.Steps-result.Retained)
	case "review_before":
		result.Count = len(result.Before)
	case "review_after":
		result.Count = len(result.After)
	case "review_automation", "review_anomaly":
		for _, event := range events {
			if event.ID == "" {
				continue
			}
			if result.Focus == "review_automation" && reviewTrigger([]string{"agent"}, event.Signals) != "" || result.Focus == "review_anomaly" && reviewTrigger([]string{"anomaly"}, event.Signals) != "" {
				result.Count++
			}
		}
	case "review_alternative":
		for _, event := range events {
			if event.ID != "" && reviewTrigger([]string{"anomaly", "agent", "workflow"}, event.Signals) == "" {
				result.Count++
			}
		}
	case "trace_origin":
		result.Count = result.Related
	}
	return result, err
}

func (s *Server) manualReview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, ok := pathUUID(w, r)
	if !ok {
		return
	}
	var in struct {
		Confirm   bool   `json:"confirm"`
		Cancel    bool   `json:"cancel"`
		Status    bool   `json:"status"`
		RequestID string `json:"request_id"`
	}
	if !api.DecodeJSON(w, r, &in, 1024) {
		return
	}
	actions := 0
	for _, action := range []bool{in.Confirm, in.Cancel, in.Status} {
		if action {
			actions++
		}
	}
	if actions != 1 || (in.Cancel || in.Status) && in.RequestID == "" {
		api.Error(w, 422, "review_confirmation")
		return
	}
	ctx := r.Context()
	admission := s.manualReviewAdmission(r)
	var request *store.ManualReviewRequest
	var status store.ManualReviewRequestStatus
	var started, committed bool
	if in.RequestID != "" {
		parsed, err := uuid.Parse(in.RequestID)
		if err != nil || parsed == uuid.Nil || parsed.String() != in.RequestID {
			api.Error(w, 422, "review_request_id")
			return
		}
		request, err = s.manualReviewRequest(r, in.RequestID, id)
		if err != nil {
			s.manualReviewFailure(w, r, err)
			return
		}
		var found bool
		if in.Cancel {
			status, found, err = s.managementStore().EndManualReviewRequest(ctx, *request, "cancelled", admission)
			if err != nil {
				s.manualReviewFailure(w, r, err)
				return
			}
			if !found {
				api.Error(w, 404, "review_request_not_found")
				return
			}
			api.JSON(w, 200, map[string]any{"review_request": status})
			return
		}
		status, found, err = s.managementStore().ReadManualReviewRequest(ctx, *request, admission)
		if err != nil {
			s.manualReviewFailure(w, r, err)
			return
		}
		if found {
			api.JSON(w, 200, map[string]any{"review_request": status})
			return
		}
		if in.Status {
			api.Error(w, 404, "review_request_not_found")
			return
		}
		defer func() {
			if !started || committed {
				return
			}
			state := "failed"
			if ctx.Err() != nil {
				state = "cancelled"
			}
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			if _, _, err := s.managementStore().EndManualReviewRequest(cleanup, *request, state, nil); err != nil {
				slog.Warn("manual_review_request_terminal_unavailable", "component", "control")
			}
		}()
	}
	states, err := s.reviewStates(ctx)
	st := reviewAt(states, 1)
	if err != nil {
		s.storageError(w, err)
		return
	}
	feed, err := canonical.Marshal(st.Feed)
	if err != nil {
		s.storageError(w, err)
		return
	}
	prepare := func(result reviewResult) error {
		if request == nil {
			if admission != nil {
				return admission(ctx)
			}
			return nil
		}
		readEvidence := func(ctx context.Context, tx *sql.Tx) ([]byte, error) {
			return s.readManualReviewMaterial(ctx, tx, id, result.Steps)
		}
		var err error
		status, started, err = s.managementStore().BeginManualReviewRequest(ctx, *request, st.Version, result.manualMaterial, feed, readEvidence, admission)
		if err == nil && !started {
			return errManualReviewRequestAlreadyStarted
		}
		return err
	}
	reviewCtx := ctx
	if request != nil {
		reviewCtx = store.WithManualReviewExecution(ctx, *request, admission)
	}
	result, err := s.reviewSessionWithStart(reviewCtx, id, 0, st.Feed, true, "auto", 0, 0, prepare)
	if errors.Is(err, errManualReviewRequestAlreadyStarted) {
		api.JSON(w, 200, map[string]any{"review_request": status})
		return
	}
	if err != nil {
		s.manualReviewFailure(w, r, err)
		return
	}
	raw, err := canonical.Marshal(result)
	if err != nil {
		s.storageError(w, err)
		return
	}
	readEvidence := func(ctx context.Context, tx *sql.Tx) ([]byte, error) {
		return s.readManualReviewMaterial(ctx, tx, id, result.Steps)
	}
	receipt, err := s.managementStore().CommitManualReview(ctx, id, st.Version, raw, result.manualMaterial, feed, request, readEvidence, admission)
	if err != nil {
		s.manualReviewFailure(w, r, err)
		return
	}
	committed = true
	var requestStatus *store.ManualReviewRequestStatus
	if request != nil {
		status.State, status.ResultSHA256, status.AuditID, status.AuditHash = "completed", receipt.ResultSHA256, receipt.AuditID, receipt.AuditHash
		requestStatus = &status
	}
	api.JSON(w, 200, struct {
		reviewResult
		Receipt store.ManualReviewReceipt        `json:"review_receipt"`
		Request *store.ManualReviewRequestStatus `json:"review_request,omitempty"`
	}{result, receipt, requestStatus})
}

var errManualReviewRequestAlreadyStarted = errors.New("manual review request already has durable status")

func (s *Server) manualReviewRequest(r *http.Request, id, session string) (*store.ManualReviewRequest, error) {
	request := &store.ManualReviewRequest{ID: id, Session: session}
	if llm.ReviewConfigured(s.Config) {
		request.ModelTimeout = s.Config.ReviewCallTimeout()
	}
	if actor, ok := r.Context().Value(operatorSessionKey{}).(operator.Session); ok {
		request.AccountRevision = actor.Account.Revision
	}
	policy, _ := r.Context().Value(policyContextKey{}).(policyContext)
	// Bind the current site and its actual authorized policy commitment. The
	// digest does not expose the policy or identity in a response.
	raw, err := canonical.Marshal(struct {
		Home       enterprise.Binding
		Permission enterprise.Permission
		Digest     string
	}{policy.home, policy.permission, policy.digest})
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(raw)
	request.ScopeSHA256 = hex.EncodeToString(digest[:])
	return request, nil
}

func (s *Server) manualReviewFailure(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errReviewMissing):
		api.Error(w, 404, "no_retained_events")
	case errors.Is(err, errReviewVersion):
		api.Error(w, 409, "review_conflict")
	case errors.Is(err, store.ErrManualReviewRequestConflict):
		api.Error(w, 409, "review_request_conflict")
	case errors.Is(err, operator.ErrInvalid):
		s.operatorFailure(w, err)
	case errors.Is(err, enterprise.ErrScope):
		s.rejectSiteGrant(w, r)
	default:
		s.storageError(w, err)
	}
}

func (s *Server) manualReviewAdmission(r *http.Request) func(context.Context) error {
	admitted, named := r.Context().Value(operatorSessionKey{}).(operator.Session)
	if !named {
		return nil
	}
	token, ok := api.BearerToken(r)
	return func(ctx context.Context) error {
		if !ok {
			return operator.ErrInvalid
		}
		now := time.Now()
		current, err := s.operatorSessions.Verify(ctx, s.operatorRegistry(), token, now)
		if err != nil || current.Account != admitted.Account || current.Reference != admitted.Reference {
			return operator.ErrInvalid
		}
		if s.Config.EnterprisePolicyFile != "" {
			admittedPolicy, ok := r.Context().Value(policyContextKey{}).(policyContext)
			if !ok {
				return enterprise.ErrScope
			}
			home, err := enterprise.ParseBinding(s.Config.EnterpriseSite)
			if err != nil || home != admittedPolicy.home {
				return enterprise.ErrScope
			}
			policy, err := enterprise.LoadSitePolicy(s.Config.EnterprisePolicyFile)
			if err != nil {
				return enterprise.ErrScope
			}
			digest, err := policy.Authorize(admittedPolicy.home, current.Account, admittedPolicy.permission, now)
			if err != nil || digest != admittedPolicy.digest {
				return enterprise.ErrScope
			}
		}
		return nil
	}
}

// Consume at most one bounded page per tick. Only completed batches advance the
// watermark. Model I/O never runs inside a write transaction or on ingestion.
func (s *Server) reviewLoop(ctx context.Context, done chan<- struct{}) {
	defer close(done)
	var active sync.WaitGroup
	defer active.Wait()
	timer := time.NewTicker(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			// A peer may have enabled the first rule since this process started.
			states, err := s.reviewStates(ctx)
			if err != nil {
				s.reviewer.readOnly.failed.Store(true)
				s.reviewer.assisted.failed.Store(true)
				continue
			}
			s.reviewer.updateEnabled(states)
			for _, assist := range []bool{false, true} {
				lane := s.reviewer.lane(assist)
				if !lane.enabled.Load() || !lane.busy.CompareAndSwap(false, true) {
					continue
				}
				active.Add(1)
				go func() {
					defer active.Done()
					defer lane.busy.Store(false)
					err := s.runReviewLane(ctx, states, assist)
					if ctx.Err() != nil {
						return
					}
					lane.last.Store(time.Now().Unix())
					if errors.Is(err, errReviewVersion) {
						return
					}
					if err != nil && !lane.failed.Swap(true) {
						slog.Warn("automatic review paused at last committed position", "assisted", assist)
					}
					if err == nil {
						lane.failed.Store(false)
					}
				}()
			}
		}
	}
}

func reviewTrigger(allowed, signals []string) string {
	behavior := slices.ContainsFunc(signals, agentmark.Behavior)
	if behavior && slices.Contains(allowed, "behavior") {
		return "behavior"
	}
	marked := slices.ContainsFunc(signals, agentmark.Known)
	if marked && slices.Contains(allowed, "framework") {
		return "framework"
	}
	for _, rule := range []struct {
		kind string
		keys []string
	}{
		{"anomaly", []string{"sql_probe", "shell_probe", "instruction_override", "planted_credential", "restore_write_attempt", "job_denied"}},
		{"agent", []string{"agent_trace", "semantic_followup", "scanner"}},
		{"workflow", []string{"job_changed", "job_matched", "handoff_ssh_joined", "handoff_mcp_joined", "handoff_review_complete"}},
	} {
		if !slices.Contains(allowed, rule.kind) {
			continue
		}
		if (marked || behavior) && rule.kind == "agent" {
			return "agent"
		}
		for _, key := range rule.keys {
			if slices.Contains(signals, key) {
				return rule.kind
			}
		}
	}
	if slices.Contains(allowed, "visit") {
		return "visit"
	}
	return ""
}
func (s *Server) reviewBatch(ctx context.Context) error {
	states, err := s.reviewStates(ctx)
	if err != nil {
		return err
	}
	s.reviewer.updateEnabled(states)
	var first error
	for _, assist := range []bool{false, true} {
		lane := s.reviewer.lane(assist)
		if !lane.busy.CompareAndSwap(false, true) {
			continue
		}
		err := s.runReviewLane(ctx, states, assist)
		lane.busy.Store(false)
		if err != nil && (first == nil || errors.Is(first, errReviewVersion)) {
			first = err
		}
	}
	return first
}

// Only merge consumers wait for compatible lower slots. Waiters don't
// occupy a worker or a lease. Each lane has independent local capacity.
func (s *Server) runReviewLane(ctx context.Context, states []reviewState, assist bool) error {
	limit := 2
	if assist {
		limit = store.AssistedReviewWorkers
	}
	workers := make(chan struct{}, limit)
	done := make([]chan struct{}, len(states))
	errs := make([]error, len(states))
	var active sync.WaitGroup
	for i, st := range states {
		if !st.Config.Enabled || st.Config.Assist != assist {
			continue
		}
		done[i] = make(chan struct{})
		active.Add(1)
		go func() {
			defer active.Done()
			defer close(done[i])
			if st.Config.Merge {
				for j, lower := range states[:i] {
					if sameReview(st, lower) {
						<-done[j]
					}
				}
			}
			select {
			case workers <- struct{}{}:
				defer func() { <-workers }()
			case <-ctx.Done():
				errs[i] = ctx.Err()
				return
			}
			ruleCtx := ctx
			if !assist {
				var cancel context.CancelFunc
				ruleCtx, cancel = context.WithTimeout(ctx, readReviewRuleSlice)
				defer cancel()
			}
			errs[i] = s.runReviewRule(ruleCtx, st)
		}()
	}
	active.Wait()
	var first error
	for _, err := range errs {
		if err != nil && (first == nil || errors.Is(first, errReviewVersion)) {
			first = err
		}
	}
	return first
}

func (s *Server) runReviewRule(ctx context.Context, st reviewState) error {
	ok, err := s.managementStore().ReviewActive(ctx, st.Config.Scope)
	if err != nil || !ok {
		return err
	}
	head, err := s.managementStore().ReviewHead(ctx)
	if err != nil {
		return err
	}
	if head < st.Cursor {
		return errReviewVersion
	}
	if st.Config.Merge {
		// A lower slot may still be running in a different process. Only
		// consume its committed prefix, including deliberate skips/fallbacks.
		states, err := s.reviewStates(ctx)
		if err != nil {
			return err
		}
		for _, lower := range states {
			if sameReview(st, lower) {
				head = min(head, lower.Cursor)
			}
		}
	}
	if head <= st.Cursor {
		return nil
	}
	pending, err := s.pendingReview(ctx, st)
	if err != nil {
		return err
	}
	configured := llm.ReviewConfigured(s.Config)
	if pending != nil && (pending.Reserved || (pending.Reason == "model_unconfigured" || pending.Reason == "invalid_config") && !configured || pending.RetryAfter > time.Now().Unix()) {
		return nil
	}
	pending = nil
	owner, err := uuid.NewRandom()
	if err != nil {
		return err
	}
	claim, acquired, err := s.managementStore().ClaimReview(ctx, store.ReviewClaimRequest{ModelTimeout: s.Config.ReviewCallTimeout(), Slot: st.Slot, Version: st.Version, Assist: st.Config.Assist, Cursor: st.Cursor, Scope: st.Config.Scope, Owner: owner.String()})
	if err != nil || !acquired {
		return err
	}
	ctx, cancel := context.WithDeadline(ctx, time.UnixMilli(claim.ExpiresMS))
	defer cancel()
	samples, err := s.managementStore().ReviewSamples(ctx, st.Cursor)
	if err != nil {
		return err
	}
	type sample struct {
		sequence             int64
		id, session, trigger string
		step                 int
		reason               string
	}
	var selected, unknown []sample
	end := st.Cursor
	for _, r := range samples {
		if r.Sequence > head {
			end = head
			break
		}
		item := sample{sequence: r.Sequence, id: r.ID, session: r.Session, step: r.Step}
		raw, node, sensor := r.Raw, r.Node, r.Sensor
		end = item.sequence
		if item.id == "" {
			if r.Kind == "interaction" {
				item.id, item.reason = r.SourceID, store.ReviewObservationUnavailable
				unknown = append(unknown, item)
			}
			continue
		}
		if !reviewNodeMatches(st.Config.Scope.Node, node, sensor) {
			continue
		}
		var signals []string
		if err = json.Unmarshal([]byte(raw), &signals); err != nil {
			return err
		}
		item.trigger = reviewTrigger(st.Config.Triggers, signals)
		if item.trigger != "" {
			selected = append(selected, item)
		}
	}
	// An empty or final retained page can still have a higher historical
	// stream watermark. No unidentified position is assumed eligible.
	if len(samples) < store.ReviewSampleLimit && head > end {
		end = head
	}
	if end == st.Cursor {
		return nil
	}
	now := time.Now().Unix()
	var completed []reviewRun
	var skipped []sample
	var duplicate map[string]string
	if st.Config.Merge && len(selected) > 0 {
		duplicate, err = s.completedReviews(ctx, st, end)
		if err != nil {
			return err
		}
	}
	seen := map[string]bool{}
	for _, item := range selected {
		if reason := duplicate[item.id]; reason != "" {
			item.reason = reason
			skipped = append(skipped, item)
			continue
		}
		item.reason = "cooldown"
		if st.Config.Cooldown > 0 {
			key := item.session + "|" + item.trigger
			if seen[key] {
				skipped = append(skipped, item)
				continue
			}
			seen[key] = true
			recent, err := s.managementStore().RecentReview(ctx, st.Slot, item.session, st.Version, item.trigger, now-int64(st.Config.Cooldown))
			if err != nil {
				return err
			}
			if recent {
				skipped = append(skipped, item)
				continue
			}
		}
		// A preceding model request can outlive its rule. Drop queued
		// work before reserving more usage, and recheck at commit.
		if !s.reviewer.enabled.Load() {
			return errReviewVersion
		}
		current, err := s.managementStore().ReviewVersion(ctx, st.Slot)
		if err != nil {
			return err
		}
		valid, err := s.managementStore().ReviewActive(ctx, st.Config.Scope)
		if err != nil {
			return err
		}
		if current != st.Version || !valid {
			return errReviewVersion
		}
		itemCtx := ctx
		var prior string
		if st.Config.Assist {
			prior, err = s.managementStore().ReviewReservation(ctx, st.Slot, st.Version, item.sequence)
			if err != nil {
				return err
			}
			itemCtx = store.WithReviewExecution(ctx, claim, st.Config.Scope, item.sequence, item.id)
		}
		if st.Config.Assist && (prior != "" || !configured) {
			pending = &store.ReviewPending{Sequence: item.sequence, Event: item.id, Reason: "model_unconfigured"}
			if s.Config.ReviewURL != "" && s.Config.ReviewModel != "" {
				pending.Reason = "invalid_config"
			}
			if prior != "" {
				pending.Reason, pending.Reserved, pending.CallID = store.ReviewPriorResultUnavailable, true, prior
			}
			end = item.sequence - 1
			break
		}
		result, err := s.reviewSession(itemCtx, item.session, item.step, st.Feed, st.Config.Assist, st.Config.Task, st.Slot, st.Config.DailyCap)
		if errors.Is(err, errReviewMissing) {
			item.reason = store.ReviewEvidenceUnavailable
			skipped = append(skipped, item)
			continue
		}
		if err != nil {
			return err
		}
		if st.Config.Assist && (result.Source != "model" || result.Analysis == nil || !result.Reserved || result.CallID == "") {
			if result.Source == "model" {
				result.Reason = "invalid_response"
			}
			pending = &store.ReviewPending{Sequence: item.sequence, Event: item.id, Reason: result.Reason, Reserved: result.Reserved, CallID: result.CallID}
			end = item.sequence - 1
			break
		}
		completed = append(completed, reviewRun{item.sequence, st.Version, item.id, item.trigger, now, st.Config.Scope, result})
		// Commit this prefix before another call could exhaust the lease.
		if len(completed) == 4 || st.Config.Assist && time.Until(time.UnixMilli(claim.ExpiresMS)) < s.Config.ReviewCallTimeout()+5*time.Second {
			end = item.sequence
			break
		}
	}
	batch := store.ReviewBatch{Slot: st.Slot, Version: st.Version, Cursor: st.Cursor, End: end, Scope: st.Config.Scope, Claim: &claim, Pending: pending}
	last := st.Cursor
	for _, item := range samples {
		if item.Sequence > end {
			break
		}
		if item.Sequence <= last {
			return errReviewVersion
		}
		if item.Sequence > last+1 {
			batch.Gaps = append(batch.Gaps, store.ReviewStreamGap{First: last + 1, Last: item.Sequence - 1})
		}
		last = item.Sequence
	}
	if end > last {
		batch.Gaps = append(batch.Gaps, store.ReviewStreamGap{First: last + 1, Last: end})
	}
	for _, run := range completed {
		raw, err := json.Marshal(run)
		if err != nil {
			return err
		}
		batch.Completed = append(batch.Completed, store.ReviewCompletion{Sequence: run.Sequence, Session: run.Result.Session, Trigger: run.Trigger, Event: run.Event, Created: run.Created, Raw: raw})
	}
	for _, item := range skipped {
		batch.Skipped = append(batch.Skipped, store.ReviewOmission{Sequence: item.sequence, Event: item.id, Reason: item.reason})
	}
	for _, item := range unknown {
		if item.sequence <= end {
			batch.Skipped = append(batch.Skipped, store.ReviewOmission{Sequence: item.sequence, Event: item.id, Reason: item.reason})
		}
	}
	return s.managementStore().CommitReviewBatch(ctx, batch)
}
