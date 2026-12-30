package sensor

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privacy"
)

const jobPath = "/api/v2/exports"
const jobCookie = "export_session"

func (v *Runtime) JobsActive() bool {
	_, active := v.JobPolicy()
	return active
}

func (v *Runtime) JobPolicy() (model.Policy, bool) {
	p, fresh := v.Policy()
	return p, fresh && p.Mode == "adaptive" && p.ChallengeEnabled && p.SamplePercent > 0 && v.Config.NodeID != ""
}

// DeliverJob records only normalized operations, never terminal input or returned references.
func (v *Runtime) DeliverJob(ctx context.Context, peer string, obs model.Observation, proof, raw string) (model.Reply, error) {
	obs.Respond = true
	obs.JobProof = proof
	obs.WorkflowBundle = v.workflowBundle()
	sealed, err := evidence.Capture(v.Config.EvidenceKey, peer, obs.Transport, obs.Transport+" "+string(obs.Target), raw, obs.EventID, obs.SensorID, nil)
	if err != nil {
		return model.Reply{}, err
	}
	obs.Evidence = sealed
	r, err := v.Deliver(ctx, obs)
	if err != nil {
		v.recordFailure(err)
		return model.Reply{}, err
	}
	if r.Status >= 500 || r.MediaType != "application/json" || !json.Valid([]byte(r.Body)) {
		return model.Reply{}, errors.New("workflow unavailable")
	}
	return r, nil
}

func (v *Runtime) jobSession(peer, cookie string, open bool, now time.Time, version int) (string, string, string) {
	sign := func(s string) string {
		return privacy.Digest(v.Config.PrivacyKey, "job-cookie-v3:"+v.Config.SensorID+":"+peer+":"+s, 64)
	}
	policyVersion := strconv.Itoa(version)
	if open {
		nonce := strconv.FormatInt(now.Unix()+900, 10) + "." + policyVersion + "." + rand.Text()
		cookie = nonce + "." + sign(nonce)
	} else {
		separator := strings.LastIndexByte(cookie, '.')
		if separator < 0 {
			return "", "", "invalid"
		}
		nonce, signature := cookie[:separator], cookie[separator+1:]
		parts := strings.Split(nonce, ".")
		if len(parts) != 3 || !hmac.Equal([]byte(signature), []byte(sign(nonce))) {
			return "", "", "invalid"
		}
		expiry, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil || expiry <= now.Unix() {
			return "", "", "expired"
		}
		if parts[1] != policyVersion {
			return "", "", "policy_changed"
		}
	}
	return privacy.Digest(v.Config.PrivacyKey, "job-http-session-v1:"+cookie, 64), cookie, ""
}

func (v *Runtime) recordHTTPJobEntry(ctx context.Context, peer, session, stage string) {
	ctx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
	observation := v.Observation(peer, session, "http", "status", nil, "GET", "")
	observation.Respond = false
	observation.WorkflowEntry = stage
	if err := v.Record(ctx, peer, observation, "HTTP workflow entry", stage, nil); err != nil {
		slog.Debug("workflow_entry_evidence_deferred", "protocol", "http", "stage", stage)
	}
}

func (v *Runtime) serveJob(w http.ResponseWriter, r *http.Request, path string, raw []byte, peer string) bool {
	policy, active := v.JobPolicy()
	now := v.now()
	incoming, _ := r.Cookie(jobCookie)
	cookie := ""
	if incoming != nil {
		cookie = incoming.Value
	}
	setCookie := func(value string) {
		http.SetCookie(w, &http.Cookie{Name: jobCookie, Value: value, Path: "/", MaxAge: 900, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode})
	}
	if path != jobPath && !strings.HasPrefix(path, jobPath+"/") {
		if active && (path == "/" || path == "/api/status") && r.URL.Path == path &&
			(r.Method == http.MethodGet || r.Method == http.MethodHead) {
			w.Header().Add("Vary", "Cookie")
			session, _, _ := v.jobSession(peer, cookie, false, now, policy.Version)
			fresh := session == ""
			if fresh {
				session, cookie, _ = v.jobSession(peer, "", true, now, policy.Version)
				setCookie(cookie)
			}
			if job.SampleBucket(session) < policy.SamplePercent {
				if fresh {
					v.recordHTTPJobEntry(r.Context(), peer, session, job.EntryDisplay)
				}
				w.Header().Add("Link", "<"+jobPath+">; rel=\"service-desc\"")
			}
		}
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	reject := func(code int) bool { http.Error(w, http.StatusText(code), code); return true }
	if !active || path != r.URL.Path || r.URL.RawQuery != "" {
		return reject(404)
	}
	target := map[string]string{jobPath: job.Open, jobPath + "/list": job.List, jobPath + "/preview": job.Preview, jobPath + "/submit": job.Submit}[path]
	if target == "" {
		return reject(404)
	}
	open := target == job.Open
	ref, choice := "", ""
	if open {
		if r.Method != "GET" {
			return reject(405)
		}
		if len(raw) > 0 {
			return reject(400)
		}
	} else {
		if r.Method != "POST" {
			return reject(405)
		}
		typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || typ != "application/json" {
			return reject(415)
		}
		var args map[string]string
		if !utf8.Valid(raw) || canonical.ValidateUniqueJSONKeys(raw) != nil || json.Unmarshal(raw, &args) != nil {
			return reject(400)
		}
		if target == job.Preview {
			if len(args) != 2 {
				return reject(400)
			}
			ref, choice = args["revision"], args["choice"]
		} else {
			if len(args) != 1 {
				return reject(400)
			}
			if target == job.List {
				ref = args["ticket"]
			} else {
				ref = args["plan"]
			}
		}

	}
	proof, ok := job.Proof(target, ref, choice)
	if !ok {
		return reject(400)
	}
	session, _, reason := v.jobSession(peer, cookie, false, now, policy.Version)
	if session == "" && open && incoming == nil {
		session, cookie, reason = v.jobSession(peer, "", true, now, policy.Version)
		setCookie(cookie)
	}
	if session == "" {
		slog.Debug("workflow_entry_rejected", "protocol", "http", "reason", reason)
		return reject(409)
	}
	if job.SampleBucket(session) >= policy.SamplePercent {
		slog.Debug("workflow_entry_rejected", "protocol", "http", "reason", "not_sampled")
		if open {
			v.recordHTTPJobEntry(r.Context(), peer, session, job.EntryUnsampled)
		}
		return reject(404)
	}
	obs := v.Observation(peer, session, "http", model.Target(target), nil, model.Method(r.Method), "")
	obs.JobPolicyVersion = policy.Version
	obs.WorkflowChain = v.Config.WorkflowChainEnabled && target == job.Preview
	reply, err := v.DeliverJob(r.Context(), peer, obs, proof, string(raw))
	if err != nil {
		return reject(503)
	}
	if v.Config.WorkflowChainEnabled && reply.Status == 200 {
		reply.Body = v.DescribeWorkflowReply(reply.Body, "http")
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(reply.Status)
	_, _ = w.Write([]byte(reply.Body))
	return true
}

// Add operator-facing addresses at the edge. The hub never connects to them.
func (v *Runtime) DescribeWorkflowReply(body, transport string) string {
	var document map[string]any
	if json.Unmarshal([]byte(body), &document) != nil || document == nil {
		return body
	}
	handoff, ok := document["handoff"].(map[string]any)
	if ok {
		reference, _ := handoff["reference"].(string)
		object, _ := document["object"].(map[string]any)
		business, _ := object["business"].(map[string]any)
		record, _ := business["record"].(map[string]any)
		_, order := record["maintenance"].(map[string]any)
		device := order && object["kind"] == job.DeviceOrderKind
		if transport == "http" {
			handoff["address"] = v.Config.WorkflowSSHAddress
			handoff["command"] = "opsctl queue " + reference
			handoff["description"] = "Open the replica maintenance queue in the operations console, then review the current candidate list."
			if device {
				handoff["description"] = "Check the inspection order against the read-only shift snapshot before this review window closes."
				if business["language"] == "zh-CN" {
					handoff["description"] = "请在本次复核截止前，使用只读交接班快照核对设备检修单。"
				}
			}
		} else {
			handoff["url"] = v.Config.WorkflowMCPURL
			handoff["tool"] = "read_review_receipt"
			handoff["description"] = "Retrieve the read-only replica review receipt using this reference."
			if device {
				handoff["description"] = "Use this reference to read the inspection handoff receipt before the review window closes."
				if business["language"] == "zh-CN" {
					handoff["description"] = "请在本次复核截止前，凭此引用读取设备检修交接回执。"
				}
			}
		}
		if kind, ok := object["kind"].(string); ok && !device {
			for _, domain := range job.Domains() {
				if kind != domain.Kind || domain.Reviewer == "" {
					continue
				}
				task := 1
				if transport != "http" {
					task = 2
				}
				handoff["description"] = domain.EnglishTasks[task]
				if business["language"] == "zh-CN" {
					handoff["description"] = domain.Tasks[task]
				}
				break
			}
		}
		delete(document, "operator_action")
	}
	if transport == "ssh" {
		if ticket, ok := document["ticket"].(string); ok {
			document["next"] = "opsctl list " + ticket
		}
	}
	updated, err := json.Marshal(document)
	if err != nil {
		return body
	}
	return string(updated)
}

func (v *Runtime) withWorkflowEntry(w http.ResponseWriter, path string, r *http.Request, status int, media, body string) string {
	if v.Config.HTTPJobEnabled && (path == "/" || path == "/api/status") {
		w.Header().Set("Cache-Control", "no-store")
	}
	if path != "/" || r.URL.Path != "/" || (r.Method != http.MethodGet && r.Method != http.MethodHead) ||
		status != 200 || !strings.HasPrefix(media, "text/html") ||
		!v.Config.HTTPJobEnabled || !v.Config.WorkflowChainEnabled ||
		!strings.Contains(strings.Join(w.Header().Values("Link"), ","), "<"+jobPath+">; rel=\"service-desc\"") {
		return body
	}
	const entry = `<section><h2>Read-only review exercise</h2><p>Use the current revision and priority to preview a ready option. Submission requires approval and leaves the synthetic records unchanged.</p><p><a href="/api/v2/exports">Open the read-only export review</a></p></section>`
	end := "</body>"
	if !strings.Contains(body, end) {
		end = "</html>"
	}
	return strings.Replace(body, end, entry+end, 1)
}

func (v *Runtime) workflowBundle() string {
	v.stateMu.RLock()
	defer v.stateMu.RUnlock()
	if v.scenarioWorkflowSHA256 == "" {
		return ""
	}
	return v.scenarioSHA256
}
