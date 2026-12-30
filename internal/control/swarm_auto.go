package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/store"
)

type swarmAutoRequest struct {
	swarmChange
	Digest string `json:"plan_sha256"`
}

type swarmAutoGraph struct {
	Industry string           `json:"industry"`
	Layers   []swarmAutoLayer `json:"layers"`
	Links    []swarmAutoLink  `json:"links"`
}

type swarmAutoResult struct {
	swarmPlan
	swarmAutoGraph
	Current        swarmAutoGraph `json:"current"`
	OK             bool           `json:"ok"`
	Reason         string         `json:"reason"`
	Digest         string         `json:"plan_sha256"`
	Added          int            `json:"added"`
	AddedServices  int            `json:"added_services"`
	Rollback       bool           `json:"rollback_available"`
	RollbackDigest string         `json:"rollback_sha256"`
	Replayed       bool           `json:"replayed"`
}

// A tagged receipt in the existing release metadata column is committed in
// the same transaction as the plan. Normal releases still store null and
// trials retain their original format. Never accept a trial as an auto plan.
type swarmAutoReceipt struct {
	Action   string `json:"auto_release"`
	Industry string `json:"industry"`
	Digest   string `json:"plan_sha256"`
}

func (m *swarmManager) loadReleaseState(raw []byte) error {
	var a swarmAutoReceipt
	if err := json.Unmarshal(raw, &a); err != nil {
		return err
	}
	if a.Action == "" {
		return json.Unmarshal(raw, &m.trial)
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || len(fields) != 3 {
		return errors.New("invalid automatic release metadata")
	}
	m.auto = &a
	if m.current.Revision == 1 {
		m.previous = &swarmPlan{Cards: []swarmCard{}}
	}
	return nil
}

func swarmAutoDigest(before swarmPlan, after []swarmCard, industry string) string {
	raw, _ := json.Marshal(struct {
		Before   swarmPlan
		After    []swarmCard
		Industry string
	}{before, after, industry})
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

func (a swarmAutoReceipt) matches(current swarmPlan, previous *swarmPlan) bool {
	if previous == nil || previous.Revision+1 != current.Revision {
		return false
	}
	if _, ok := swarmAutoCores[a.Industry]; !ok {
		return false
	}
	before, after := *previous, current.Cards
	switch a.Action {
	case "auto":
	case "auto_rollback":
		if current.Revision < 2 {
			return false
		}
		before, after = swarmPlan{Revision: current.Revision - 2, Cards: current.Cards}, previous.Cards
	default:
		return false
	}
	return len(after) > len(before.Cards) && sameSwarm(after[:len(before.Cards)], before.Cards) &&
		a.Digest == swarmAutoDigest(before, after, a.Industry)
}

func (s *Server) swarmAuto(w http.ResponseWriter, r *http.Request, in *swarmAutoRequest) {
	w.Header().Set("Cache-Control", "no-store")
	if in != nil {
		if s.Config.EnterprisePolicyFile != "" {
			api.Error(w, 403, "placement_denied")
			return
		}
		_, err := hex.DecodeString(in.Digest)
		if !in.Confirm || in.Expected < 0 || len(in.Digest) != 64 || err != nil || r.URL.RawQuery != "" || r.URL.ForceQuery ||
			in.Cards != nil || in.Node != "" || in.Draft != 0 || in.Effort != nil || in.Record != nil || in.LeaseEvidence != nil {
			api.Error(w, 422, "invalid_swarm_auto")
			return
		}
	}
	out, err := s.runSwarmAuto(r.Context(), in)
	if errors.Is(err, errSwarmConflict) {
		api.Error(w, 409, "swarm_conflict")
		return
	}
	if err != nil {
		s.storageError(w, err)
		return
	}
	out.Layers, out.Links = swarmAutoTopology(out.Cards)
	api.JSON(w, 200, out)
}

func (m *swarmManager) autoResult() swarmAutoResult {
	out := swarmAutoResult{swarmPlan: m.current}
	out.Current.Layers, out.Current.Links = swarmAutoTopology(m.current.Cards)
	if a := m.auto; a != nil && a.Action == "auto" {
		out.Rollback, out.RollbackDigest = true, a.Digest
		out.Current.Industry = a.Industry
	}
	return out
}

func (m *swarmManager) autoSuccess(replay bool) swarmAutoResult {
	out := m.autoResult()
	out.OK, out.Reason, out.Replayed = true, "ok", replay
	out.Digest, out.Industry = m.auto.Digest, m.auto.Industry
	if m.auto.Action == "auto" {
		out.countAdded(len(m.previous.Cards))
	}
	return out
}

func (out *swarmAutoResult) countAdded(start int) {
	out.Added = len(out.Cards) - start
	for _, card := range out.Cards[start:] {
		out.AddedServices += len(card.Services)
	}
}

// The preview is advisory. Rebuild it under the same lock as exchangeCapacity
// and release CAS. A repeated request only acknowledges the exact current head.
func (s *Server) runSwarmAuto(ctx context.Context, in *swarmAutoRequest) (swarmAutoResult, error) {
	m := &s.swarm
	if in == nil {
		m.mu.RLock()
		defer m.mu.RUnlock()
	} else {
		m.mu.Lock()
		defer m.mu.Unlock()
	}
	if in != nil && in.Expected != m.current.Revision {
		if a := m.auto; a != nil && in.Expected == m.current.Revision-1 && in.Action == a.Action && in.Digest == a.Digest {
			return m.autoSuccess(true), nil
		}
		return swarmAutoResult{}, errSwarmConflict
	}
	out := m.autoResult()
	rollback := in != nil && in.Action == "auto_rollback"
	switch {
	case s.Config.EnterprisePolicyFile != "":
		out.Reason = "approval_required"
	case m.trial != nil:
		out.Reason = "trial_active"
	case rollback:
		if !out.Rollback || in.Digest != out.RollbackDigest {
			return out, errSwarmConflict
		}
		out.Cards, out.Industry, out.Digest, out.Reason = m.previous.Cards, m.auto.Industry, m.auto.Digest, "ok"
	default:
		scene, _, err := s.distributedScene(ctx)
		if err != nil {
			return out, err
		}
		nodes, _, err := s.topologyNodes(ctx, time.Now())
		if err != nil {
			return out, err
		}
		out.Industry = swarmAutoIndustry(scene, m.current.Cards)
		if m.auto != nil && m.auto.Action == "auto" {
			out.Industry = m.auto.Industry
		}
		out.Cards, out.Reason = m.autoCards(nodes, s.Config.MaxNodes, out.Industry, time.Now())
		if out.Reason == "insufficient_capacity" && len(m.current.Cards) == 0 && scene.Version == 0 {
			// A compact freight site can still cover all four layers without
			// publishing a factory that cannot hand off its shipments.
			out.Industry = "logistics"
			out.Cards, out.Reason = m.autoCards(nodes, s.Config.MaxNodes, out.Industry, time.Now())
		}
		if out.Reason == "ok" {
			out.countAdded(len(m.current.Cards))
			out.Digest = swarmAutoDigest(m.current, out.Cards, out.Industry)
			generations := make(map[string]int)
			for _, n := range nodes {
				if n.Registration == "active" {
					generations[n.ID] = n.RegistrationVersion
				}
			}
			for _, c := range out.Cards {
				if generations[c.Node] != c.Generation {
					out.Reason = "preflight_failed"
					break
				}
			}
		}
	}
	if out.Reason == "ok" {
		checks, err := s.Store.PreflightRelease(ctx, out.Cards, s.Config.EnterpriseSite)
		if err != nil {
			return out, err
		}
		if !validCards(out.Cards) || !m.fits(out.Cards, s.Config.MaxNodes, time.Now()) ||
			slices.ContainsFunc(checks, func(c store.ReleaseBindingCheck) bool { return c.Reason != "ok" }) {
			out.Reason = "preflight_failed"
		}
	}
	out.OK = out.Reason == "ok"
	if in == nil {
		return out, nil
	}
	if !out.OK || in.Digest != out.Digest {
		return out, errSwarmConflict
	}
	// Use the standard full release action so the store repeats registration,
	// binding checks, audit and management outbox in the write transaction.
	change := swarmChange{Expected: in.Expected, Confirm: true, Cards: out.Cards}
	receipt := &swarmAutoReceipt{Action: in.Action, Industry: out.Industry, Digest: out.Digest}
	if err := s.commitSwarmLocked(ctx, change, receipt); err != nil {
		return out, err
	}
	return m.autoSuccess(false), nil
}
