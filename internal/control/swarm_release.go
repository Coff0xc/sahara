package control

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/swarm"
)

type swarmChange struct {
	Placement     *store.PlacementGuard `json:"-"`
	Action        string                `json:"action"`
	Expected      int                   `json:"expected"`
	Cards         []swarmCard           `json:"cards"`
	Confirm       bool                  `json:"confirm"`
	Node          string                `json:"node,omitempty"`
	Draft         int                   `json:"draft,omitempty"`
	Record        *validationRecord     `json:"record,omitempty"`
	LeaseEvidence *poolEvidence         `json:"lease_evidence,omitempty"`
	Effort        *decoyEffort          `json:"effort,omitempty"`
}

type swarmTrial struct {
	Review  string      `json:"review_id,omitempty"`
	Node    string      `json:"node"`
	Before  []swarmCard `json:"before"`
	Desired []swarmCard `json:"desired"`
}

// Only a changed, deployed node can be a canary. Withdrawals remain pending
// until promotion; readiness always requires a nonempty service assignment.
func (t swarmTrial) firstBatch() []swarmCard {
	i := slices.IndexFunc(t.Desired, func(c swarmCard) bool { return c.Node == t.Node })
	if i < 0 {
		return nil
	}
	result := slices.Clone(t.Before)
	for j, c := range result {
		if c.Node == t.Node {
			next := t.Desired[i]
			if c.Generation == next.Generation && c.Language == next.Language && c.RequirePurchase == next.RequirePurchase && c.RequireArtifact == next.RequireArtifact && slices.Equal(c.Services, next.Services) {
				return nil
			}
			result[j] = next
			return result
		}
	}
	return append(result, t.Desired[i])
}

func (t swarmTrial) rollback(nodes []topologyNode, limits map[string]int) []swarmCard {
	result := []swarmCard{}
	for _, card := range t.Before {
		if len(card.Services) <= limits[card.Node] && slices.ContainsFunc(nodes, func(n topologyNode) bool {
			return n.ID == card.Node && n.RegistrationVersion == card.Generation && n.Registration == "active"
		}) {
			result = append(result, card)
		}
	}
	return result
}

func sameSwarm(a, b []swarmCard) bool { return reflect.DeepEqual(a, b) }

func checkArtifactCanary(d store.WorkflowDeployment, report swarm.ArtifactCheck, at time.Time) error {
	e := d.Definition.Enterprise
	if !d.Loaded || d.Bundle != report.Bundle || e == nil || e.Input.Template != "artifact-search" || !at.Before(e.Input.PlacementUntil) || !at.Before(e.HistoryEnd) {
		return errSwarmConflict
	}
	view, revision := e.ProjectAt("http", at)
	if view.Record == nil || view.Record.Permission != "preview_only" || revision != report.Revision || view.ContentSHA256 != report.Digest {
		return errSwarmConflict
	}
	return nil
}

func swarmOwner(ctx context.Context) string {
	if session, ok := ctx.Value(operatorSessionKey{}).(operator.Session); ok {
		return "operator:" + session.Account.ID
	}
	return "legacy:admin"
}

func swarmReadiness(plan swarmPlan, nodes []topologyNode, reports map[string]swarmObservation, now time.Time) map[string]bool {
	ready := make(map[string]bool, len(plan.Cards))
	for _, card := range plan.Cards {
		id := card.Node
		ready[id] = false
		a, ok := reports[id]
		if !ok || a.Generation != card.Generation || a.Revision != plan.Revision || a.At > now.Unix() || now.Unix()-a.At >= 30 || a.Checks < 1 || len(a.Failures) > 0 {
			continue
		}
		if card.RequirePurchase && (a.Purchase == "" || a.PurchaseRevision < 1 || a.PurchaseDigest == "") {
			continue
		}
		if card.RequireArtifact != (a.Artifact != nil) || !a.Report.Valid() {
			continue
		}
		for _, n := range nodes {
			if n.ID != id || n.Registration != "active" || n.RegistrationVersion != card.Generation || n.DesiredPolicy.Mode == "paused" {
				continue
			}
			bundle := a.Purchase
			if a.Artifact != nil {
				bundle = a.Artifact.Bundle
			}
			if bundle != "" && !slices.ContainsFunc(n.Scenarios, func(assignment store.ScenarioAssignment) bool {
				return assignment.State == "active" && assignment.Applied && assignment.AppliedSHA256 == bundle
			}) {
				continue
			}
			for _, h := range n.Services {
				if h.Name == "http" && h.State == "ready" && h.PolicyStatus == "matched" {
					ready[id] = true
				}
			}
		}
	}
	return ready
}

type swarmRevision struct {
	swarmPlan
	Owner   string `json:"owner"`
	Created int64  `json:"created"`
	Action  string `json:"action"`
	Draft   int    `json:"draft,omitempty"`
}

func (s *Server) swarmHistory(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	history := []swarmRevision{}
	var draft *swarmRevision
	items, saved, err := s.managementStore().ReleaseHistory(ctx, swarmOwner(ctx), 30)
	if err != nil {
		s.storageError(w, err)
		return
	}
	decode := func(item store.ReleaseRecord) (swarmRevision, error) {
		v := swarmRevision{Owner: item.Owner, Created: item.Created, Action: item.Action, Draft: item.Draft}
		v.Revision = item.Revision
		if json.Unmarshal(item.Cards, &v.Cards) != nil || !validCards(v.Cards) {
			return v, errors.New("invalid stored swarm configuration")
		}
		return v, nil
	}
	if saved != nil {
		v, err := decode(*saved)
		if err != nil {
			s.storageError(w, err)
			return
		}
		draft = &v
	}
	for _, item := range items {
		v, err := decode(item)
		if err != nil {
			s.storageError(w, err)
			return
		}
		history = append(history, v)
	}
	api.JSON(w, 200, map[string]any{"history": history, "draft": draft})
}

func (s *Server) saveSwarmDraft(w http.ResponseWriter, r *http.Request, c swarmChange) {
	ctx := r.Context()
	s.swarm.mu.RLock()
	fits := s.swarm.fits(c.Cards, s.Config.MaxNodes, time.Now())
	s.swarm.mu.RUnlock()
	if !fits {
		api.Error(w, 409, "swarm_conflict")
		return
	}
	owner := swarmOwner(ctx)
	err := s.managementStore().SaveReleaseDraft(ctx, owner, c.Expected, c.Draft, c.Cards)
	if errors.Is(err, errSwarmConflict) {
		api.Error(w, 409, "swarm_conflict")
		return
	}
	if err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, map[string]int{"draft": c.Draft + 1})
}
