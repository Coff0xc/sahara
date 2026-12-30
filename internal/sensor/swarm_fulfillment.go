package sensor

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privacy"
	"github.com/Coff0xc/sahara/internal/simflow"
)

const (
	fulfillmentCookie   = "fulfillment_session"
	fulfillmentLifetime = 15 * time.Minute
	fulfillmentLimit    = 512
)

func fulfillmentPath(path string) bool {
	return path == "/fulfillment/v1/orders" || path == "/fulfillment/v1/reservations"
}

type fulfillmentSession struct {
	issued time.Time
	book   *SimFlowSession

	// Serialize a view's version check with its operation and returned
	// workspace metadata. The same cookie can be used in multiple tabs.
	mu      sync.Mutex
	version string
}

type fulfillmentVisit struct {
	*fulfillmentSession
	generation         int
	key, token, action string
	resource           string // set only for registered industry routes
}

// All access to the release's session map is under swarm.mu. A session's
// Book serializes its own admissions without locking out other visitors.
func (s *swarmRuntime) expireFulfillment(now time.Time) {
	for key, session := range s.fulfillment {
		if now.Before(session.issued) || now.Sub(session.issued) >= fulfillmentLifetime {
			delete(s.fulfillment, key)
		}
	}
}

func (s *swarmRuntime) currentFulfillment(f *fulfillmentVisit, now time.Time) bool {
	return s.fulfillment[f.key] == f.fulfillmentSession &&
		!now.Before(f.issued) && now.Sub(f.issued) < fulfillmentLifetime &&
		!now.Before(s.seen) && now.Sub(s.seen) <= policyStaleAfter
}

func (v *Runtime) beginFulfillment(w http.ResponseWriter, r *http.Request, generation, revision int, resource string) *fulfillmentVisit {
	w.Header().Set("Cache-Control", "no-store")
	origin := "http://" + r.Host
	if r.TLS != nil {
		origin = "https://" + r.Host
	}
	write := r.Method == http.MethodPost
	sites := r.Header.Values("Sec-Fetch-Site")
	if write && (len(r.Header.Values("Origin")) != 1 || !strings.EqualFold(r.Header.Get("Origin"), origin) ||
		len(sites) > 1 || len(sites) == 1 && sites[0] != "same-origin") {
		api.Error(w, 403, "origin_denied")
		return nil
	}
	cookie, namespace := fulfillmentCookie, "fulfillment"
	if resource != "" {
		cookie, namespace = businessCookie, "business"
	}
	scope := func(token string) string {
		return privacy.Digest(v.Config.PrivacyKey, strings.Join([]string{
			namespace, v.Config.EnterpriseSite, v.Config.SensorID, strings.ToLower(origin), token,
		}, "\x00"), 64)
	}
	f := fulfillmentVisit{resource: resource, generation: generation}
	if cookies := r.CookiesNamed(cookie); len(cookies) == 1 {
		f.key = scope(cookies[0].Value)
	}
	if !write {
		f.action = strings.TrimPrefix(r.URL.RawQuery, "action=")
	}
	s := &v.swarm
	s.mu.Lock()
	now := v.now()
	s.expireFulfillment(now)
	f.fulfillmentSession = s.fulfillment[f.key]
	route := s.routes[r.URL.Path]
	switch {
	case s.applied.Generation != generation || s.applied.Revision != revision ||
		resource == "" && route.Group != "fulfillment" || resource != "" && route.ID != resource:
		s.mu.Unlock()
		api.Error(w, 503, "unavailable")
		return nil
	case f.fulfillmentSession != nil:
		// Keep the original absolute expiry, even for an active visitor.
	case write:
		s.mu.Unlock()
		api.Error(w, 403, "session_required")
		return nil
	case len(s.fulfillment) >= fulfillmentLimit:
		s.mu.Unlock()
		api.Error(w, 429, "session_limit")
		return nil
	default:
		f.token = rand.Text()
		f.key = scope(f.token)
		f.fulfillmentSession = &fulfillmentSession{issued: now, book: v.NewSimFlowSession(), version: rand.Text()}
		if s.fulfillment == nil {
			s.fulfillment = make(map[string]*fulfillmentSession)
		}
		s.fulfillment[f.key] = f.fulfillmentSession
	}
	s.mu.Unlock()
	return &f
}

func (f *fulfillmentVisit) render(w http.ResponseWriter, r *http.Request, path, body string) string {
	if f.token != "" && r.Method == http.MethodGet {
		name, prefix := fulfillmentCookie, "/fulfillment/v1/"
		if f.resource != "" {
			name, prefix = businessCookie, "/"
		}
		http.SetCookie(w, &http.Cookie{Name: name, Value: f.token, Path: prefix,
			HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode, MaxAge: int(fulfillmentLifetime.Seconds())})
	}
	w.Header().Set("Link", "<"+path+"?action=list>; rel=\"collection\", <"+path+"?action=history>; rel=\"version-history\"")
	if f.action == "" {
		w.Header().Add("Vary", "Accept")
		for _, value := range strings.Split(r.Header.Get("Accept"), ",") {
			media, params, err := mime.ParseMediaType(value)
			if err != nil || media != "text/html" {
				continue
			}
			if q, ok := params["q"]; ok {
				if weight, err := strconv.ParseFloat(q, 64); err != nil || !(weight > 0 && weight <= 1) {
					continue
				}
			}
			w.Header().Set("Content-Language", "zh-CN")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if f.resource != "" {
				w.Header().Set("Content-Security-Policy", industryPageCSP())
				return industryPage(f.resource)
			}
			w.Header().Set("Content-Security-Policy", fulfillmentPageCSP())
			return fulfillmentPage(path)
		}
	}
	return body
}

// The synthetic code travels only in the creation reply. Neither it nor
// the tab's optimistic concurrency marker is part of a business event.
type fulfillmentReply struct {
	simflow.Result
	Enabled bool   `json:"workspace_enabled"`
	Shared  bool   `json:"workspace_shared"`
	Version string `json:"workspace_version"`
	Resume  string `json:"resume_code,omitempty"`
}

type fulfillmentHTTPCommand struct {
	simflow.Command
	version string
	resume  string
}

// A read keeps the original swarm receipt and additionally records a minimal
// business event. Writes are never reported as GET/HEAD delivery outcomes.
func (v *Runtime) applyFulfillment(r *http.Request, peer string, signals []model.Signal, f *fulfillmentVisit, cmd fulfillmentHTTPCommand) (fulfillmentReply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if cmd.version != "" && cmd.version != f.version {
		return fulfillmentReply{Result: simflow.Result{Status: 409, Code: "workspace_changed"}}, nil
	}
	accept := func(result simflow.Result) error {
		return v.admitHTTPFlow(r, peer, signals, f, model.NewSimFlowResult("http", cmd.Action, result))
	}
	var reply fulfillmentReply
	var err error
	switch cmd.Action {
	case "workspace_create", "workspace_open", "workspace_leave":
		reply.Result, reply.Resume, err = f.book.WorkspaceChecked(cmd.Action, cmd.resume, accept)
		if err == nil && reply.Status == http.StatusOK {
			f.version = rand.Text()
		}
	default:
		reply.Result, err = f.book.ApplyChecked(f.key, cmd.Command, accept)
	}
	reply.Enabled, reply.Shared, reply.Version = v.SimFlowEnabled(), f.book.Shared(), f.version
	return reply, err
}

func (v *Runtime) admitHTTPFlow(r *http.Request, peer string, signals []model.Signal, f *fulfillmentVisit, flow *model.SimFlow) error {
	peerRef := privacy.Digest(v.Config.PrivacyKey, peer, 24)
	active := func() bool {
		if r.Context().Err() != nil || v.Paused() || v.BlockedRef(peerRef) ||
			f.resource != "" && v.purchaseScenario(f.resource) != nil {
			return false
		}
		v.swarm.mu.Lock()
		defer v.swarm.mu.Unlock()
		return v.swarm.currentFulfillment(f, v.now())
	}
	if !active() || v.Config.EvidenceKey == "" {
		return errors.New("inactive fulfillment session")
	}
	if r.Method == http.MethodHead {
		return nil
	}
	obs := v.Observation(peer, f.key, "http", "simflow", signals, model.Method(r.Method), "")
	obs.Respond = false
	obs.SimFlow = flow
	summary := flow.Summary()
	sealed, err := evidence.Capture(v.Config.EvidenceKey, peer, "http", summary, summary, obs.EventID, obs.SensorID, nil)
	if err != nil || sealed == "" {
		return errors.New("fulfillment evidence unavailable")
	}
	obs.Evidence = sealed
	reply, status, err := v.deliver(r.Context(), obs)
	if err != nil || status != RecordedAtCenter || reply.Status != http.StatusOK || !active() {
		return errors.New("fulfillment admission failed")
	}
	flow.AdmittedEvent = obs.EventID.String()
	return nil
}

func (v *Runtime) readFulfillment(r *http.Request, peer string, signals []model.Signal, f *fulfillmentVisit) (string, error) {
	result, err := v.applyFulfillment(r, peer, signals, f, fulfillmentHTTPCommand{Command: simflow.Command{Action: f.action}})
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(result)
	return string(data), err
}

func (v *Runtime) writeFulfillment(w http.ResponseWriter, r *http.Request, peer string, signals []model.Signal, f *fulfillmentVisit) {
	if r.URL.RawQuery != "" || len(r.Header.Values("Content-Type")) > 1 {
		api.Error(w, 400, "invalid_request")
		return
	}
	var fields map[string]json.RawMessage
	if !api.DecodeJSON(w, r, &fields, 2048) {
		return
	}
	var cmd fulfillmentHTTPCommand
	if raw, ok := fields["workspace_version"]; ok {
		if json.Unmarshal(raw, &cmd.version) != nil || cmd.version == "" {
			api.Error(w, 400, "invalid_request")
			return
		}
		delete(fields, "workspace_version")
	}
	cmd.Command, cmd.resume = fulfillmentCommand(fields)
	result, err := v.applyFulfillment(r, peer, signals, f, cmd)
	if err != nil {
		api.Error(w, 503, "unavailable")
		return
	}
	api.JSON(w, result.Status, result)
}

// Explicit field names also reject case-folded duplicates and nulls, which
// encoding/json would otherwise silently merge or treat as zero values.
func fulfillmentCommand(fields map[string]json.RawMessage) (simflow.Command, string) {
	var cmd simflow.Command
	var resume string
	to := map[string]any{"action": &cmd.Action, "id": &cmd.ID, "item": &cmd.Item, "quantity": &cmd.Quantity, "revision": &cmd.Revision, "request_id": &cmd.RequestID, "resume_code": &resume}
	for name, raw := range fields {
		if to[name] == nil || string(raw) == "null" || json.Unmarshal(raw, to[name]) != nil {
			return simflow.Command{}, ""
		}
	}
	switch cmd.Action {
	case "workspace_create", "workspace_leave":
		if len(fields) == 1 {
			return cmd, ""
		}
	case "workspace_open":
		if len(fields) == 2 && resume != "" {
			return cmd, resume
		}
	}
	if fields["resume_code"] != nil || cmd.RequestID == "" || fields["revision"] != nil && cmd.Revision <= 0 {
		return simflow.Command{}, ""
	}
	switch cmd.Action {
	case "create":
		if fields["id"] == nil && fields["revision"] == nil {
			return cmd, ""
		}
	case "update", "confirm", "cancel", "dispatch", "receive", "return", "settle", "start", "complete":
		if fields["item"] == nil && (cmd.Action == "update" || cmd.Action == "receive" || fields["quantity"] == nil) {
			return cmd, ""
		}
	}
	return simflow.Command{}, ""
}
