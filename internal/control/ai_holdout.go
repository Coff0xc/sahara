package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

// The custodian and two reviewers exchange sealed files outside the server.
// Only commitments are retained. Audit readers cannot see any of the votes.
type holdoutTask struct {
	Ref           string `json:"ref"`
	Domain        string `json:"domain"`
	Source        string `json:"source"`
	Organization  string `json:"organization_sha256"`
	Template      string `json:"template_sha256"`
	At            int64  `json:"observed_unix"`
	Definition    string `json:"definition_sha256"`
	Expected      string `json:"expected"`
	Authorization string `json:"authorization_sha256,omitempty"`
}
type holdoutFrame struct {
	DevelopmentOrganizations []string      `json:"development_organizations"`
	DevelopmentTemplates     []string      `json:"development_templates"`
	Cutoff                   int64         `json:"cutoff_unix"`
	Refresh                  int64         `json:"refresh_unix"`
	Items                    []holdoutTask `json:"items"`
}
type holdoutVote struct {
	Ref   string `json:"ref"`
	Value string `json:"value"`
}
type holdoutBallot struct {
	Salt  string        `json:"salt"`
	Votes []holdoutVote `json:"votes"`
}
type holdoutObservation struct {
	Ref       string `json:"ref"`
	Evidence  string `json:"evidence_sha256"`
	Baseline  string `json:"baseline"`
	Candidate string `json:"candidate"`
}

func holdoutDigest(v any) string         { raw, _ := json.Marshal(v); return trialprotocol.HashHex(raw) }
func holdoutValidDecision(s string) bool { return s == "allowed" || s == "denied" || s == "unknown" }
func (f holdoutFrame) packet() []string {
	if f.Cutoff <= 0 || f.Refresh <= f.Cutoff || len(f.Items) == 0 || len(f.Items) > 200 || len(f.DevelopmentOrganizations) == 0 || len(f.DevelopmentTemplates) == 0 {
		return nil
	}
	for _, list := range [][]string{f.DevelopmentOrganizations, f.DevelopmentTemplates} {
		for _, d := range list {
			if !trialprotocol.ValidSHA256(d) {
				return nil
			}
		}
	}
	var refs []string
	seen := map[string]bool{}
	for _, t := range f.Items {
		if !trialprotocol.SafeToken(t.Ref, 64) || slices.Contains(refs, t.Ref) || !trialprotocol.ValidSHA256(t.Organization) || !trialprotocol.ValidSHA256(t.Template) ||
			!trialprotocol.ValidSHA256(t.Definition) || seen[t.Definition] || slices.Contains(f.DevelopmentOrganizations, t.Organization) ||
			slices.Contains(f.DevelopmentTemplates, t.Template) || t.At <= f.Cutoff || t.At >= f.Refresh || t.At > time.Now().Unix() ||
			!trialprotocol.SafeToken(t.Domain, 64) || (t.Expected != "allowed" && t.Expected != "denied") ||
			!slices.Contains([]string{"synthetic", "authorized_application", "human"}, t.Source) || (t.Source != "synthetic" && !trialprotocol.ValidSHA256(t.Authorization)) {
			return nil
		}
		refs = append(refs, t.Ref)
		seen[t.Definition] = true
	}
	slices.Sort(refs)
	return refs
}

type holdoutGroup struct {
	Tasks       int `json:"tasks"`
	Unknown     int `json:"unknown"`
	Regressions int `json:"regressions"`
	Recoveries  int `json:"recoveries"`
}
type holdoutResult struct {
	Reasons     map[string][]string      `json:"unresolved_reasons"`
	BySource    map[string]*holdoutGroup `json:"by_source"`
	ByDomain    map[string]*holdoutGroup `json:"by_domain"`
	Disputes    []string                 `json:"disputes"`
	Paired      int                      `json:"paired"`
	Agreed      int                      `json:"agreed"`
	Unknown     int                      `json:"unknown"`
	Agreement   *float64                 `json:"agreement"`
	UnknownRate float64                  `json:"unknown_rate"`
	RefreshDue  bool                     `json:"refresh_due"`
}

func (f holdoutFrame) score(ballots []holdoutBallot, observations []holdoutObservation) (*holdoutResult, error) {
	result := &holdoutResult{BySource: map[string]*holdoutGroup{}, ByDomain: map[string]*holdoutGroup{}, Disputes: []string{}, RefreshDue: f.Refresh <= time.Now().Unix()}
	obs := map[string]holdoutObservation{}
	result.Reasons = map[string][]string{}
	evidence := map[string]bool{}
	labels := map[string][]string{}
	for _, b := range ballots {
		for _, v := range b.Votes {
			labels[v.Ref] = append(labels[v.Ref], v.Value)
		}
	}
	for _, o := range observations {
		if !trialprotocol.ValidSHA256(o.Evidence) || evidence[o.Evidence] || len(labels[o.Ref]) != 2 || obs[o.Ref].Ref != "" ||
			!holdoutValidDecision(o.Baseline) || !holdoutValidDecision(o.Candidate) {
			return nil, errHoldout
		}
		obs[o.Ref] = o
		evidence[o.Evidence] = true
	}
	for _, t := range f.Items {
		v := labels[t.Ref]
		if len(v) != 2 {
			return nil, errHoldout
		}
		if v[0] != "unknown" && v[1] != "unknown" {
			result.Paired++
			if v[0] == v[1] {
				result.Agreed++
			}
		}
		disputed := v[0] != t.Expected || v[1] != t.Expected
		if disputed {
			result.Disputes = append(result.Disputes, t.Ref)
		}
		o, found := obs[t.Ref]
		unknown := disputed || !found || o.Baseline == "unknown" || o.Candidate == "unknown"
		if unknown {
			result.Unknown++
			if v[0] == "unknown" || v[1] == "unknown" {
				result.Reasons[t.Ref] = append(result.Reasons[t.Ref], "missing_label")
			} else if v[0] != v[1] {
				result.Reasons[t.Ref] = append(result.Reasons[t.Ref], "disagreement")
			} else if disputed {
				result.Reasons[t.Ref] = append(result.Reasons[t.Ref], "expectation_conflict")
			}
			if !found {
				result.Reasons[t.Ref] = append(result.Reasons[t.Ref], "missing_observation")
			} else if o.Baseline == "unknown" || o.Candidate == "unknown" {
				result.Reasons[t.Ref] = append(result.Reasons[t.Ref], "uncertain_observation")
			}
		}
		if result.ByDomain[t.Domain] == nil {
			result.ByDomain[t.Domain] = &holdoutGroup{}
		}
		if result.BySource[t.Source] == nil {
			result.BySource[t.Source] = &holdoutGroup{}
		}
		for _, g := range []*holdoutGroup{result.ByDomain[t.Domain], result.BySource[t.Source]} {
			g.Tasks++
			switch {
			case unknown:
				g.Unknown++
			case o.Baseline == t.Expected && o.Candidate != t.Expected:
				g.Regressions++
			case o.Baseline != t.Expected && o.Candidate == t.Expected:
				g.Recoveries++
			}
		}
	}
	result.UnknownRate = float64(result.Unknown) / float64(len(f.Items))
	if result.Paired > 0 {
		ratio := float64(result.Agreed) / float64(result.Paired)
		result.Agreement = &ratio
	}
	return result, nil
}

var errHoldout = errors.New("invalid holdout commitment")

func (s *Server) aiTrialHoldout(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action       string               `json:"action"`
		Frame        *holdoutFrame        `json:"frame,omitempty"`
		Digest       string               `json:"frame_sha256,omitempty"`
		Ballots      []holdoutBallot      `json:"ballots,omitempty"`
		Observations []holdoutObservation `json:"observations,omitempty"`
	}
	if !api.DecodeJSON(w, r, &in, 256<<10) {
		return
	}
	ctx := r.Context()
	actor := "operator:" + ctx.Value(operatorSessionKey{}).(operator.Session).Account.ID
	reject := func() { api.Error(w, 422, "invalid_holdout") }
	var refs []string
	if in.Action == "freeze" || in.Action == "report" {
		if in.Frame == nil {
			reject()
			return
		}
		refs = in.Frame.packet()
		if refs == nil || (in.Action == "freeze" && in.Frame.Refresh <= time.Now().Unix()) {
			reject()
			return
		}
		in.Digest = holdoutDigest(in.Frame)
	} else if in.Action == "vote" && len(in.Ballots) == 1 && trialprotocol.ValidSHA256(in.Digest) && in.Frame == nil {
		b := in.Ballots[0]
		if !trialprotocol.ValidSHA256(b.Salt) || len(b.Votes) == 0 || len(b.Votes) > 200 {
			reject()
			return
		}
		for _, v := range b.Votes {
			if !holdoutValidDecision(v.Value) || slices.Contains(refs, v.Ref) {
				reject()
				return
			}
			refs = append(refs, v.Ref)
		}
		slices.Sort(refs)
	} else {
		reject()
		return
	}
	if (in.Action == "report" && len(in.Ballots) != 2) || (in.Action == "freeze" && len(in.Ballots) > 0) || (in.Action != "report" && len(in.Observations) > 0) {
		reject()
		return
	}
	response := map[string]any{"frame_sha256": in.Digest}
	broken := errors.New("invalid audit chain")
	err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		ok, err := s.Store.VerifyAuditTransaction(ctx, tx)
		if err != nil {
			return err
		}
		if !ok {
			return broken
		}
		rows, err := tx.QueryContext(ctx, `SELECT json_extract(detail,'$.actor'),json_extract(detail,'$.packet'),json_extract(detail,'$.ballot') FROM audit WHERE action='ai_holdout' AND json_extract(detail,'$.frame')=? ORDER BY id`, in.Digest)
		if err != nil {
			return err
		}
		defer rows.Close()
		owner := ""
		committed := map[string]string{}
		packet := holdoutDigest(refs)
		for rows.Next() {
			var who, p, b string
			if err := rows.Scan(&who, &p, &b); err != nil {
				return err
			}
			if p != packet {
				return errHoldout
			}
			if b == "" {
				owner = who
			} else {
				committed[b] = who
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		ballot := ""
		switch in.Action {
		case "freeze":
			if owner != "" {
				return errHoldout
			}
			response["blind_refs"] = refs
		case "vote":
			ballot = holdoutDigest(in.Ballots[0])
			if owner == "" || owner == actor || len(committed) >= 2 || committed[ballot] != "" {
				return errHoldout
			}
			for _, reviewer := range committed {
				if reviewer == actor {
					return errHoldout
				}
			}
			response["ballot_sha256"] = ballot
		case "report":
			if owner != actor || len(committed) != 2 || holdoutDigest(in.Ballots[0]) == holdoutDigest(in.Ballots[1]) {
				return errHoldout
			}
			for _, b := range in.Ballots {
				if committed[holdoutDigest(b)] == "" {
					return errHoldout
				}
			}
			result, err := in.Frame.score(in.Ballots, in.Observations)
			if err != nil {
				return err
			}
			response["report"] = result
			return s.Store.Audit(ctx, tx, "ai_holdout_report", map[string]any{"frame": in.Digest, "observations": holdoutDigest(in.Observations), "result": holdoutDigest(result)})
		}
		return s.Store.Audit(ctx, tx, "ai_holdout", map[string]any{"frame": in.Digest, "packet": packet, "ballot": ballot})
	})
	if errors.Is(err, broken) {
		api.Error(w, 409, "audit_integrity_failed")
		return
	}
	if errors.Is(err, errHoldout) {
		reject()
		return
	}
	if err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, response)
}
