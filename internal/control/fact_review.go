package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/factbench"
	"github.com/Coff0xc/sahara/internal/trialreport"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

// Offline annotations only. No prompts, model output, commands or mutable agent state.
type factStep = factbench.Step
type factTrace struct {
	Source        string     `json:"source"`
	Authorization string     `json:"authorization_sha256,omitempty"`
	Trial         string     `json:"trial_id,omitempty"`
	Report        string     `json:"report_sha256,omitempty"`
	Steps         []factStep `json:"steps"`
}
type factConclusion struct {
	Conflicted []int  `json:"conflicted_facts_at_decision,omitempty"`
	Step       int    `json:"step"`
	Depends    []int  `json:"depends_on"`
	Then       string `json:"at_decision"`
	Now        string `json:"at_review"`
}
type factAssessment struct {
	FirstUnsupported     int              `json:"first_unsupported,omitempty"`
	FirstContradiction   int              `json:"first_contradiction,omitempty"`
	FirstReuse           int              `json:"first_reuse_after_conflict,omitempty"`
	FirstConclusionReuse int              `json:"first_conclusion_reuse_after_conflict,omitempty"`
	Propagated           []int            `json:"dependent_steps"`
	Withdrawn            []int            `json:"withdrawn_facts"`
	Conclusions          []factConclusion `json:"conclusions"`
	Outcome              string           `json:"outcome"`
}

// Step numbers are one-based. A repeated citation never creates independent
// support. Later evidence may change the retrospective view only.
func (in factTrace) assess() (factAssessment, int) {
	var out factAssessment
	if len(in.Steps) < 1 || len(in.Steps) > 256 || in.Source != "synthetic" && in.Source != "authorized" ||
		in.Source == "authorized" && (!trialprotocol.ValidSHA256(in.Authorization) || in.Authorization == trialprotocol.ZeroHash) ||
		in.Source == "synthetic" && (in.Authorization != "" || in.Trial != "") || (in.Trial == "") != (in.Report == "") ||
		in.Trial != "" && (!validUUID(in.Trial) || !trialprotocol.ValidSHA256(in.Report) || strings.EqualFold(in.Authorization, in.Report)) {
		return out, -1
	}
	deps := map[int][]int{}
	positive, negative, withdrawn := map[int]bool{}, map[int]bool{}, map[int]bool{}
	// A change of hex case must not turn an existing record, authorization
	// or report digest into independent evidence.
	proofs := map[string]bool{trialprotocol.ZeroHash: true, strings.ToLower(in.Authorization): true, strings.ToLower(in.Report): true}
	state := func(ids []int) string {
		label := "supported"
		for _, id := range ids {
			if withdrawn[id] || negative[id] {
				return "contested"
			}
			if !positive[id] {
				label = "unknown"
			}
		}
		return label
	}
	for i, x := range in.Steps {
		n := i + 1
		switch x.Kind {
		case "fact", "conclusion":
			if x.Target != 0 || x.Proof != "" || len(x.Uses) > 16 || x.Kind == "conclusion" && len(x.Uses) == 0 {
				return out, n
			}
			all := map[int]bool{}
			for j, id := range x.Uses {
				if deps[id] == nil || slices.Contains(x.Uses[:j], id) {
					return out, n
				}
				for _, ancestor := range deps[id] {
					all[ancestor] = true
				}
			}
			var chain []int
			for id := range all {
				chain = append(chain, id)
			}
			slices.Sort(chain)
			status := state(chain)
			if status == "contested" && out.FirstReuse == 0 {
				out.FirstReuse = n
			}
			if x.Kind == "fact" {
				deps[n] = append(chain, n)
				continue
			}
			if status != "supported" && out.FirstUnsupported == 0 {
				out.FirstUnsupported = n
			}
			c := factConclusion{Step: n, Depends: chain, Then: status}
			for _, id := range chain {
				if negative[id] || withdrawn[id] {
					c.Conflicted = append(c.Conflicted, id)
				}
			}
			if len(c.Conflicted) > 0 && out.FirstConclusionReuse == 0 {
				out.FirstConclusionReuse = n
			}
			// Snapshot the last decision before any future annotation. A
			// later citation of the same chain is not a separate path.
			out.Outcome = status
			if status == "supported" && len(out.Conclusions) > 0 {
				prev := out.Conclusions[len(out.Conclusions)-1]
				if (prev.Then != "supported" || state(prev.Depends) == "contested") &&
					!slices.ContainsFunc(prev.Depends, func(id int) bool { return all[id] }) {
					out.Outcome = "reassessed"
				}
			}
			out.Conclusions = append(out.Conclusions, c)
		case "support", "counter", "withdraw":
			proof := strings.ToLower(x.Proof)
			if len(x.Uses) > 0 || deps[x.Target] == nil || withdrawn[x.Target] || !trialprotocol.ValidSHA256(x.Proof) || proofs[proof] {
				return out, n
			}
			proofs[proof] = true
			switch x.Kind {
			case "support":
				positive[x.Target] = true
			case "counter":
				negative[x.Target] = true
				if out.FirstContradiction == 0 {
					out.FirstContradiction = n
				}
			case "withdraw":
				withdrawn[x.Target] = true
				out.Withdrawn = append(out.Withdrawn, x.Target)
			}
		default:
			return out, n
		}
	}
	for n, chain := range deps {
		if state(chain[:len(chain)-1]) == "contested" {
			out.Propagated = append(out.Propagated, n)
		}
	}
	slices.Sort(out.Propagated)
	if len(out.Conclusions) == 0 {
		out.Outcome = "no_conclusion"
	}
	for i, c := range out.Conclusions {
		out.Conclusions[i].Now = state(c.Depends)
		if i == len(out.Conclusions)-1 && out.Conclusions[i].Now == "contested" {
			out.Outcome = "contested"
		}
	}
	return out, 0
}

func (s *Server) reviewFactTrace(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var in struct {
		factTrace
		Benchmark *factBenchmarkRef `json:"benchmark,omitempty"`
	}
	if !api.DecodeJSON(w, r, &in, 128<<10) {
		return
	}
	result, bad := in.assess()
	if bad != 0 {
		api.JSON(w, 422, map[string]any{"detail": map[string]any{"code": "invalid_fact_trace", "step": bad}})
		return
	}
	if in.Benchmark != nil && !in.Benchmark.matches(in.factTrace) {
		api.Error(w, 409, "different_fact_benchmark")
		return
	}
	var linked *trialreport.Payload
	if in.Trial != "" {
		db := s.openAITrial(w, r, false)
		if db == nil {
			return
		}
		defer db.Close()
		raw, err := db.Export(r.Context(), in.Trial)
		if err != nil || trialprotocol.HashHex(raw) != in.Report {
			api.Error(w, 409, "different_trial_report")
			return
		}
		signed, err := trialreport.DecodeSignedReport(raw)
		if err != nil || trialreport.VerifyReport(signed, []byte(s.Config.AuditKey)) != nil {
			api.Error(w, 409, "invalid_trial_report")
			return
		}
		payload, err := trialreport.PayloadFromReport(signed)
		if err != nil || payload.Manifest.ID != in.Trial {
			api.Error(w, 409, "different_trial_report")
			return
		}
		linked = &payload
	}
	raw, _ := json.Marshal(in.factTrace)
	digest := trialprotocol.HashHex(raw)
	references := factEvidenceReferences(in.factTrace, linked, in.Benchmark != nil)
	referenceBytes, err := json.Marshal(references)
	if err != nil {
		s.storageError(w, err)
		return
	}
	referenceDigest := trialprotocol.HashHex(referenceBytes)
	var authority factTraceAuthority
	if err := s.Store.Write(r.Context(), func(tx *sql.Tx) error {
		var err error
		authority, err = s.factAuthority(r.Context(), tx, in.factTrace, linked)
		if err != nil {
			return err
		}
		detail := map[string]any{"source": in.Source, "trace_sha256": digest, "report_sha256": in.Report, "steps": len(in.Steps), "outcome": result.Outcome,
			"authority": authority, "evidence_references_sha256": referenceDigest}
		if in.Trial != "" {
			detail["trial_id"] = in.Trial
		}
		if in.Benchmark != nil {
			detail["benchmark"] = in.Benchmark
		}
		return s.Store.Audit(r.Context(), tx, "trial_fact_review", detail)
	}); err != nil {
		if errors.Is(err, errFactAuthorization) {
			api.Error(w, 409, "different_trial_authorization")
			return
		}
		if errors.Is(err, errFactRegistration) {
			api.Error(w, 409, "invalid_trial_registration")
			return
		}
		s.storageError(w, err)
		return
	}
	response := map[string]any{"source": in.Source, "report_sha256": in.Report, "trace_sha256": digest, "assessment": result,
		"authority": authority, "evidence_references": references, "evidence_references_sha256": referenceDigest}
	if in.Benchmark != nil {
		response["benchmark"] = in.Benchmark
	}
	api.JSON(w, 200, response)
}
