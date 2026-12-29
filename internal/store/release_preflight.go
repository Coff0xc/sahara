package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/swarm"
	"github.com/Coff0xc/sahara/internal/world"
)

// ReleaseBindingCheck is a management-only projection. Asset identifiers,
// deployment digests and the actual contents of a release stay local.
type ReleaseBindingCheck struct {
	Node       string `json:"node"`
	Service    string `json:"service"`
	Template   string `json:"template"`
	Reason     string `json:"reason"`
	Dependency string `json:"dependency,omitempty"`
}

func missingBindingAsset(access *world.WorkflowState) string {
	switch {
	case !access.UpstreamReady:
		return "upstream_data"
	case !access.SnapshotAvailable:
		return "snapshot"
	case access.Alias == "":
		return "alias"
	}
	return ""
}

// A frozen inventory is optional for existing templates. If explicitly bound,
// every dependency and grant for the cross-protocol read must still be present.
func bindingProblem(e *job.Enterprise, template string, at time.Time) string {
	if e == nil || e.Input.Template != template || template == "purchase-review" && e.Input.Purchase == nil {
		return "template_mismatch"
	}
	if !at.Before(e.HistoryEnd) || !at.Before(e.Input.PlacementUntil) {
		return "expired"
	}
	if access := e.Inventory.WorkflowState(); access != nil {
		if missingBindingAsset(access) != "" {
			return "missing_asset"
		}
		if !access.ReadMetadata || !access.PreviewObject || !access.ReviewReceipt {
			return "permission_missing"
		}
	}
	return "ok"
}

func (s *Store) bindingAt(ctx context.Context, tx *sql.Tx, card ReleaseCard, template, site string, at time.Time) (*job.Enterprise, string, error) {
	var generation int
	var revoked bool
	err := tx.QueryRowContext(ctx, "SELECT version, revoked FROM nodes WHERE id=?", card.Node).Scan(&generation, &revoked)
	if errors.Is(err, sql.ErrNoRows) || revoked {
		return nil, "node_unavailable", nil
	}
	if err != nil {
		return nil, "", err
	}
	if card.Generation != generation {
		return nil, "generation_mismatch", nil
	}
	d, err := WorkflowDeploymentTx(ctx, tx, card.Node)
	if err != nil {
		return nil, "", err
	}
	id, _, assigned := strings.Cut(d.Version, "@")
	if !assigned || d.Bundle == "" {
		return nil, "missing_bundle", nil
	}
	a, err := assignmentWithLifecycleTx(ctx, tx, id, card.Node)
	if err != nil {
		return nil, "", err
	}
	if a.State != "active" {
		return nil, "missing_bundle", nil
	}
	if !a.Applied || !d.Loaded || a.AppliedSHA256 != d.Bundle || a.Version != d.Generation {
		return nil, "version_mismatch", nil
	}
	e := d.Definition.Enterprise
	if site != "" && e != nil && e.Input.Site != site {
		return nil, "site_mismatch", nil
	}
	if reason := bindingProblem(e, template, at); reason != "ok" {
		return e, reason, nil
	}
	if inv := e.Inventory; inv != nil && (inv.ScenarioID != id || inv.ScenarioRevision != a.DesiredRevision || inv.Validate(e.Input.Site) != nil) {
		return nil, "version_mismatch", nil
	}
	policy, _, err := s.readPolicyTx(ctx, tx, card.Node)
	if err != nil {
		return nil, "", err
	}
	if policy.ExpiresAt != nil && *policy.ExpiresAt <= model.Epoch(at) {
		return nil, "expired", nil
	}
	if policy.Mode != "adaptive" || !policy.ChallengeEnabled || policy.SamplePercent != 100 || policy.NarrativeProfile != "ops-portal" {
		return nil, "permission_missing", nil
	}
	return e, "ok", nil
}

func (s *Store) releaseChecksTx(ctx context.Context, tx *sql.Tx, cards []ReleaseCard, configuredSite string) ([]ReleaseBindingCheck, error) {
	at := time.Now().UTC()
	var site string
	if configuredSite != "" {
		binding, err := enterprise.ParseBinding(configuredSite)
		if err != nil {
			return nil, err
		}
		site = binding.Site
	}
	checks := []ReleaseBindingCheck{}
	for _, card := range cards {
		if !card.RequirePurchase && !card.RequireArtifact {
			continue
		}
		template, include := "purchase-review", swarm.IsPurchaseService
		if card.RequireArtifact {
			template, include = "artifact-search", swarm.IsArtifactService
		}
		e, problem, err := s.bindingAt(ctx, tx, card, template, site, at)
		if err != nil {
			return nil, err
		}
		var dependency string
		if problem == "missing_asset" {
			dependency = missingBindingAsset(e.Inventory.WorkflowState())
		}
		for _, id := range card.Services {
			if !include(id) {
				continue
			}
			reason := problem
			if reason == "ok" && card.RequirePurchase && !slices.ContainsFunc(e.Input.Steps, func(step job.ReviewStep) bool { return step.ID == id }) {
				reason = "step_missing"
			}
			checks = append(checks, ReleaseBindingCheck{Node: card.Node, Service: id, Template: template, Reason: reason, Dependency: dependency})
		}
	}
	return checks, nil
}

// PreflightRelease is informational. CommitRelease repeats the checks in its
// own write transaction so a previous preview can never authorize a release.
func (s *Store) PreflightRelease(ctx context.Context, cards []ReleaseCard, configuredSite string) ([]ReleaseBindingCheck, error) {
	var checks []ReleaseBindingCheck
	err := s.Read(ctx, func(tx *sql.Tx) error {
		var err error
		checks, err = s.releaseChecksTx(ctx, tx, cards, configuredSite)
		return err
	})
	return checks, err
}
