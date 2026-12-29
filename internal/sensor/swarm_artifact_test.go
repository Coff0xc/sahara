package sensor

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
)

func TestArtifactPublicManifest(t *testing.T) {
	at := time.Date(2027, 3, 8, 9, 0, 0, 0, time.UTC)
	view := job.BusinessView{Status: "approved", Edition: 42, EffectiveAt: &at, SourceEvent: "private-source",
		Record: &job.BusinessRecord{Edition: 42, Project: "private-project", Permission: "preview_only", Location: "releases/42/manifest.json"}}
	const manifest = `{"build":"build-000042","edition":42,"revision":1}`
	expected := fmt.Sprintf("%x", sha256.Sum256([]byte(manifest)))
	for _, id := range []string{"git", "ci", "registry"} {
		got, ok := artifactProjection(id, view, 1)
		wire, err := json.Marshal(got)
		if !ok || err != nil || strings.Contains(string(wire), "private-") || got.Build != "build-000042" ||
			got.Edition != 42 || got.Revision != 1 || got.Status != "approved" {
			t.Fatalf("%s: unexpected release: %s", id, wire)
		}
		if id == "registry" {
			if got.Manifest != "releases/42/manifest.json" || string(got.ManifestData) != manifest || got.ManifestSHA256 != expected {
				t.Fatalf("incorrect manifest: %s", wire)
			}
		} else if strings.Contains(string(wire), "manifest") || id == "ci" && got.Result != "ready" || id == "git" && got.Project != "releases" {
			t.Fatalf("%s: incorrect field visibility: %s", id, wire)
		}
	}
	for _, state := range []string{"held", "withdrawn", "expired"} {
		view.Status = state
		out, ok := artifactProjection("registry", view, 2)
		ci, ciOK := artifactProjection("ci", view, 2)
		if !ok || !ciOK || ci.Result != "held" || out.Manifest != "" || out.ManifestSHA256 != "" || len(out.ManifestData) != 0 {
			t.Fatalf("manifest remained available in %q", state)
		}
	}
	view.Status = "reapproved"
	reapproved, ok := artifactProjection("registry", view, 3)
	if !ok || reapproved.ManifestSHA256 == expected || reapproved.ManifestSHA256 == "" {
		t.Fatal("reapproval did not bind the new revision")
	}
	view.Record.Permission = "metadata_only"
	if _, ok := artifactProjection("registry", view, 3); ok {
		t.Fatal("manifest was available without permission")
	}
	view.Record.Permission = "preview_only"
	view.Record.Location = "releases/43/manifest.json"
	if _, ok := artifactProjection("registry", view, 3); ok {
		t.Fatal("another edition's manifest was accepted")
	}
}
