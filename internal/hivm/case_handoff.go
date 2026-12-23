package hivm

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/job"
)

// CaseHandoff describes an operator-approved historical task. It carries
// identifiers and evidence digests, with no client-controlled runtime options.
type CaseHandoff struct {
	Version     int         `json:"version"`
	Site        string      `json:"site"`
	Snapshot    string      `json:"case_snapshot_sha256"`
	Event       string      `json:"event_id"`
	Session     string      `json:"session_id"`
	Protocol    string      `json:"protocol"`
	Scenario    string      `json:"scenario_version"`
	Generation  int         `json:"deployment_generation"`
	Inventory   string      `json:"inventory_sha256"`
	SourceEvent string      `json:"source_event"`
	Revision    int         `json:"business_revision"`
	Request     PoolRequest `json:"request"`
}

type CasePoolDecision struct {
	Handoff  CaseHandoff  `json:"handoff"`
	Decision PoolDecision `json:"decision"`
}

// PrepareCaseHandoff accepts a bundle already verified with the site's
// trusted case key. A fresh request needs an explicit digest approval.
func PrepareCaseHandoff(bundle casework.Bundle, site, event string, seconds int) (CaseHandoff, error) {
	return prepareCaseHandoff(bundle, site, event, seconds, false)
}

// PrepareCaseReplay includes the approved scoped state for the guest workload.
func PrepareCaseReplay(bundle casework.Bundle, site, event string, seconds int) (CaseHandoff, error) {
	return prepareCaseHandoff(bundle, site, event, seconds, true)
}

func prepareCaseHandoff(bundle casework.Bundle, site, event string, seconds int, replay bool) (CaseHandoff, error) {
	if bundle.Format != casework.BusinessFormat || !poolID.MatchString(site) ||
		!validSHA256(bundle.Digest) || seconds < 5 || seconds > 3600 {
		return CaseHandoff{}, errors.New("a verified business case, expected site and bounded lease are required")
	}
	if event == "" {
		event = bundle.Snapshot.Case.Anchor
	}
	i := slices.IndexFunc(bundle.Snapshot.Facts, func(fact casework.Fact) bool { return fact.ID == event })
	if i < 0 {
		return CaseHandoff{}, errors.New("case event is absent from retained primary evidence")
	}
	fact := bundle.Snapshot.Facts[i]
	proof := fact.Business
	if proof == nil || proof.Site != site || proof.ReplyStatus != 200 ||
		!slices.Contains([]string{"approved", "reapproved"}, proof.State) ||
		!slices.Contains([]string{job.Open, job.List, job.Preview, job.Receipt}, fact.Action) {
		return CaseHandoff{}, errors.New("case event is outside the approved read-only business scope")
	}
	plan := CaseHandoff{Version: 1, Site: site, Snapshot: bundle.Digest, Event: event,
		Session: fact.Session, Protocol: fact.Protocol, Scenario: fact.ScenarioVersion,
		Generation: proof.Generation, Inventory: proof.InventorySHA256, SourceEvent: proof.SourceEvent,
		Revision: proof.Revision, Request: PoolRequest{Task: "case-" + event, VCPUs: 1, MemoryMiB: 128, Seconds: seconds, CaseReplay: true}}
	if replay {
		plan.Request.ReplayWorld = CaseWorld{Proof: *proof, Protocol: fact.Protocol, Action: fact.Action}
		if !plan.Request.ReplayWorld.valid(site) {
			return CaseHandoff{}, errors.New("invalid scoped case workload")
		}
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		return CaseHandoff{}, err
	}
	digest := sha256.Sum256(raw)
	plan.Request.BeforeSHA256 = hex.EncodeToString(digest[:])
	return plan, nil
}
