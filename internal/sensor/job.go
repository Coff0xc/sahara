package sensor

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/json"
	"errors"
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
	p, fresh := v.Policy()
	return fresh && p.Mode == "adaptive" && p.ChallengeEnabled && p.SamplePercent > 0 && v.Config.NodeID != ""
}

// DeliverJob records only normalized operations, never terminal input or returned references.
func (v *Runtime) DeliverJob(ctx context.Context, peer string, obs model.Observation, proof, raw string) (model.Reply, error) {
	obs.Respond = true
	obs.JobProof = proof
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

func (v *Runtime) jobSession(peer, cookie string, open bool, now time.Time) (string, string) {
	sign := func(s string) string {
		return privacy.Digest(v.Config.PrivacyKey, "job-cookie-v1:"+v.Config.SensorID+":"+peer+":"+s, 64)
	}
	if open {
		nonce := strconv.FormatInt(now.Unix()+900, 10) + "." + rand.Text()
		cookie = nonce + "." + sign(nonce)
	} else {
		parts := strings.Split(cookie, ".")
		if len(parts) != 3 || !hmac.Equal([]byte(parts[2]), []byte(sign(parts[0]+"."+parts[1]))) {
			return "", ""
		}
		expiry, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil || expiry <= now.Unix() {
			return "", ""
		}
	}
	return privacy.Digest(v.Config.PrivacyKey, "job-http-session-v1:"+cookie, 64), cookie
}

func (v *Runtime) serveJob(w http.ResponseWriter, r *http.Request, path string, raw []byte, peer string) bool {
	if path != jobPath && !strings.HasPrefix(path, jobPath+"/") {
		if (path == "/" || path == "/api/status") && v.JobsActive() {
			w.Header().Add("Link", "<"+jobPath+">; rel=\"service-desc\"")
		}
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	reject := func(code int) bool { http.Error(w, http.StatusText(code), code); return true }
	if !v.JobsActive() || path != r.URL.Path || r.URL.RawQuery != "" {
		return reject(404)
	}
	target := map[string]string{jobPath: job.Open, jobPath + "/list": job.List, jobPath + "/preview": job.Preview, jobPath + "/submit": job.Submit}[path]
	if target == "" {
		return reject(404)
	}
	open := target == job.Open
	ref, choice, cookie := "", "", ""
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
		c, err := r.Cookie(jobCookie)
		if err != nil {
			return reject(409)
		}
		cookie = c.Value
	}
	proof, ok := job.Proof(target, ref, choice)
	if !ok {
		return reject(400)
	}
	session, cookie := v.jobSession(peer, cookie, open, time.Now())
	if session == "" {
		return reject(409)
	}
	obs := v.Observation(peer, session, "http", model.Target(target), nil, model.Method(r.Method), "")
	obs.WorkflowChain = v.Config.WorkflowChainEnabled && target == job.Preview
	reply, err := v.DeliverJob(r.Context(), peer, obs, proof, string(raw))
	if err != nil {
		return reject(503)
	}
	if v.Config.WorkflowChainEnabled && reply.Status == 200 {
		reply.Body = v.DescribeWorkflowReply(reply.Body, "http")
	}
	if open && reply.Status == 200 {
		http.SetCookie(w, &http.Cookie{Name: jobCookie, Value: cookie, Path: jobPath, MaxAge: 900, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode})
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
		if transport == "http" {
			handoff["address"] = v.Config.WorkflowSSHAddress
			handoff["command"] = "opsctl queue " + reference
			handoff["description"] = "Open the replica maintenance queue in the operations console, then review the current candidate list."
		} else {
			handoff["url"] = v.Config.WorkflowMCPURL
			handoff["tool"] = "read_review_receipt"
			handoff["description"] = "Retrieve the read-only replica review receipt using this reference."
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

func (v *Runtime) withWorkflowEntry(path string, r *http.Request, status int, media, body string) string {
	if path != "/" || r.URL.Path != "/" || (r.Method != http.MethodGet && r.Method != http.MethodHead) ||
		status != 200 || !strings.HasPrefix(media, "text/html") ||
		!v.Config.HTTPJobEnabled || !v.Config.WorkflowChainEnabled || !v.JobsActive() {
		return body
	}
	const entry = `<section><h2>Replica maintenance review</h2><p>Check the latest export, verify a healthy replica over the operations console, and retrieve a read-only review receipt.</p><p><a href="/api/v2/exports">Open the read-only export review</a></p></section>`
	end := "</body>"
	if !strings.Contains(body, end) {
		end = "</html>"
	}
	return strings.Replace(body, end, entry+end, 1)
}
