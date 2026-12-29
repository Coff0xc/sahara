package sensor

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/swarm"
)

func (v *Runtime) artifactScenario() *job.Enterprise {
	v.stateMu.RLock()
	defer v.stateMu.RUnlock()
	b := v.scenarioBundle
	if b != nil && b.Spec.Workflow != nil {
		if e := b.Spec.Workflow.Enterprise; e != nil && e.Input.Template == "artifact-search" {
			return e
		}
	}
	return nil
}

// The public manifest is independent of the private workflow record, inventory
// digest and delivery evidence. Its exact JSON bytes are returned with the hash.
type publicManifest struct {
	Build    string `json:"build"`
	Edition  int    `json:"edition"`
	Revision int    `json:"revision"`
}

type artifactView struct {
	Resource       string          `json:"resource"`
	Build          string          `json:"build"`
	Revision       int             `json:"revision"`
	Edition        int             `json:"edition"`
	Effective      *time.Time      `json:"effective_at"`
	Status         string          `json:"status"`
	Project        string          `json:"project,omitempty"`
	Result         string          `json:"result,omitempty"`
	Manifest       string          `json:"manifest,omitempty"`
	ManifestData   json.RawMessage `json:"manifest_data,omitempty"`
	ManifestSHA256 string          `json:"manifest_sha256,omitempty"`
}

func artifactProjection(id string, view job.BusinessView, revision int) (artifactView, bool) {
	if revision < 1 || view.Edition < 1 || view.Record == nil || view.Record.Permission != "preview_only" ||
		view.EffectiveAt == nil || view.Status == "unavailable" || view.Record.Edition != view.Edition ||
		view.Record.Location != fmt.Sprintf("releases/%d/manifest.json", view.Edition) {
		return artifactView{}, false
	}
	out := artifactView{Resource: id, Build: fmt.Sprintf("build-%06d", view.Edition), Revision: revision,
		Edition: view.Edition, Status: view.Status, Effective: view.EffectiveAt}
	switch id {
	case "git":
		out.Project = "releases"
	case "ci":
		out.Result = "held"
		if view.CanPreview() {
			out.Result = "ready"
		}
	case "registry":
		if view.CanPreview() {
			data, err := json.Marshal(publicManifest{Build: out.Build, Edition: out.Edition, Revision: revision})
			if err != nil {
				return artifactView{}, false
			}
			out.Manifest = view.Record.Location
			out.ManifestData = data
			out.ManifestSHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
		}
	default:
		return artifactView{}, false
	}
	return out, true
}

func (v *Runtime) checkArtifact() *swarm.ArtifactCheck {
	e := v.artifactScenario()
	q, bound := v.reviewBinding()
	p, active := v.JobPolicy()
	if e == nil || !active || !bound || p.Version != q.PolicyVersion || p.SamplePercent != 100 {
		return nil
	}
	now := v.now()
	if !now.Before(e.Input.PlacementUntil) || !now.Before(e.HistoryEnd) {
		return nil
	}
	live, rev := e.ProjectAt("http", now)
	mcp, mcpRev := e.ProjectAt("mcp", now)
	ssh, sshRev := e.ProjectAt("ssh", now)
	history, historyRev := e.ProjectAt("http", ssh.SnapshotAt)
	if rev != mcpRev || live.ContentSHA256 == "" || live.ContentSHA256 != mcp.ContentSHA256 ||
		sshRev < 1 || sshRev > rev || sshRev != historyRev || ssh.ContentSHA256 == "" || ssh.ContentSHA256 != history.ContentSHA256 {
		return nil
	}
	for _, id := range []string{"git", "ci", "registry"} {
		if _, ok := artifactProjection(id, live, rev); !ok {
			return nil
		}
	}
	if e != v.artifactScenario() {
		return nil
	}
	return &swarm.ArtifactCheck{Bundle: q.Bundle, Revision: rev, Digest: live.ContentSHA256}
}

func (v *Runtime) artifactBody(ctx context.Context, id, event string) (string, int) {
	e := v.artifactScenario()
	q, bound := v.reviewBinding()
	if e == nil || !bound {
		return "", http.StatusServiceUnavailable
	}
	review, status := v.admittedReview(ctx, q, event)
	if status != http.StatusOK {
		return "", status
	}
	view, revision := e.ProjectAt("http", review.Observed)
	if review.Template != e.Input.Template || revision != review.Current.Revision || view.Edition != review.Current.Edition ||
		view.Status != review.Current.Status || view.EffectiveAt == nil || review.Current.Effective == nil ||
		!view.EffectiveAt.Equal(*review.Current.Effective) || v.artifactScenario() != e {
		return "", http.StatusNotFound
	}
	projection, ok := artifactProjection(id, view, revision)
	if !ok {
		return "", http.StatusNotFound
	}
	body, err := json.Marshal(projection)
	if err != nil {
		return "", http.StatusServiceUnavailable
	}
	return string(body), http.StatusOK
}
