package sensor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/narrative"
	"github.com/Coff0xc/sahara/internal/privacy"
	"github.com/Coff0xc/sahara/internal/scenario"
)

func (v *Runtime) reviewBinding() (scenario.ReviewQuery, bool) {
	v.stateMu.RLock()
	defer v.stateMu.RUnlock()
	b := v.scenarioBundle
	if !v.Config.HTTPJobEnabled || v.Config.NodeID == "" || b == nil || b.Spec.Workflow == nil || b.Spec.Workflow.Enterprise == nil ||
		b.Spec.Workflow.View("http").ID != v.scenarioRoleID || v.narrativeProfile != narrative.ProfileOpsPortal {
		return scenario.ReviewQuery{}, false
	}
	return scenario.ReviewQuery{ScenarioID: v.scenarioID, Revision: v.scenarioRevision, Bundle: v.scenarioSHA256, Workflow: v.scenarioWorkflowSHA256, PolicyVersion: v.policy.Version}, true
}

func (v *Runtime) serveReviewStatus(w http.ResponseWriter, r *http.Request, path, peer string) bool {
	q, enabled := v.reviewBinding()
	if !enabled {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex")
	w.Header().Set("Referrer-Policy", "no-referrer")
	fail := func(status int) bool {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(status)
		if r.Method != http.MethodHead {
			_, _ = io.WriteString(w, http.StatusText(status)+"\n")
		}
		return true
	}

	// The public status route accepts no login, submitted body, or arbitrary
	// parameters. Only the fixed route and normalized method reach evidence.
	method := model.Method("OTHER")
	if r.Method == http.MethodHead || r.Method == http.MethodGet {
		method = model.Method(r.Method)
	}
	session := privacy.Digest(v.Config.PrivacyKey, "review-status:"+peer+":"+strconv.FormatInt(v.now().Unix()/1800, 10), 64)
	obs := v.Observation(peer, session, "http", "status", nil, method, "")
	obs.Respond = false
	obs.Passive = v.Paused()
	summary := string(method) + " " + path + " review_status"
	sealed, err := evidence.Capture(v.Config.EvidenceKey, peer, "http", summary, summary, obs.EventID, obs.SensorID, nil)
	if err != nil {
		v.Increment("errors")
		if obs.Passive {
			v.HTTPPassiveCaptureFailures.Add(1)
		}
		return fail(503)
	}
	obs.Evidence = sealed
	if obs.Passive {
		v.queuePassiveHTTP(r.Context(), obs)
		return fail(503)
	}
	reply, err := v.Deliver(r.Context(), obs)
	if err != nil {
		v.Increment("errors")
		v.recordFailure(err)
		return fail(503)
	}
	if reply.Status == 503 && reply.Source == "fallback" {
		return fail(503)
	}
	if method == "OTHER" {
		w.Header().Set("Allow", "GET, HEAD")
		return fail(405)
	}
	if r.ContentLength != 0 || len(r.TransferEncoding) > 0 || r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.EscapedPath() != path {
		return fail(400)
	}
	p, active := v.JobPolicy()
	if !active || p.NarrativeProfile != narrative.ProfileOpsPortal || p.SamplePercent != 100 || p.Version != q.PolicyVersion {
		return fail(404)
	}
	review, status := v.admittedReview(r.Context(), q, obs.EventID.String())
	if status != 200 {
		return fail(status)
	}
	var body []byte

	if path == narrative.ReviewJSON {
		body, err = json.Marshal(review)
		if err != nil {
			return fail(503)
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	} else {
		body = []byte(narrative.ReviewHTML(*review))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", narrative.ReviewCSP())
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(200)
	if r.Method == http.MethodGet {
		_, _ = w.Write(body)
	}
	return true
}

func (v *Runtime) admittedReview(parent context.Context, q scenario.ReviewQuery, event string) (*scenario.ReviewStatus, int) {
	query := q
	query.EventID = event
	body, err := json.Marshal(query)
	if err != nil {
		return nil, 503
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	raw, err := v.controlRequest(ctx, http.MethodPost, "/internal/v1/scenario/review-status", body)
	var response struct {
		Review *scenario.ReviewStatus `json:"review"`
	}
	if err != nil || len(raw) > 4096 || ctx.Err() != nil || decodeStrict(raw, &response) != nil {
		return nil, 503
	}
	if response.Review == nil {
		return nil, 404
	}
	if !response.Review.Valid() || v.Paused() {
		return nil, 503
	}
	if current, ok := v.reviewBinding(); !ok || current != q {
		return nil, 404
	}
	return response.Review, 200
}
