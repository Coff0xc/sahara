package control

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/study"
	"github.com/Coff0xc/sahara/internal/workflow"
	"github.com/google/uuid"
)

type trainingRequest struct {
	Seats     int               `json:"seats,omitempty"`
	Action    string            `json:"action"`
	Run       string            `json:"run"`
	Answers   []string          `json:"answers"`
	Plan      string            `json:"plan"`
	Truth     string            `json:"truth"`
	Pin       string            `json:"plan_sha256"`
	Register  string            `json:"register"`
	Responses string            `json:"responses"`
	Proofs    map[string][]byte `json:"proofs"`
}
type practiceEvent struct {
	ID        string                  `json:"event_id"`
	Session   string                  `json:"session_id"`
	Business  *casework.BusinessProof `json:"business,omitempty"`
	Ref       string                  `json:"ref"`
	Origin    string                  `json:"origin"`
	Protocol  string                  `json:"protocol"`
	Source    string                  `json:"source"`
	Operation string                  `json:"operation"`
}
type practiceResult struct {
	Case      *casework.Snapshot `json:"case_file,omitempty"`
	Summary   []caseSentence     `json:"summary,omitempty"`
	Run       string             `json:"run"`
	Synthetic bool               `json:"synthetic"`
	Events    []practiceEvent    `json:"events"`
	Pairs     [][2]string        `json:"pairs"`
	Solutions []string           `json:"solutions,omitempty"`
	Errors    int                `json:"errors"`
	Tasks     []workflow.Task    `json:"tasks,omitempty"`
}

// The training namespace never writes to the site's session, evidence,
// or case tables. Reconstruct the same synthetic run for grading.
func practice(run string, answers []string) practiceResult {
	result := practiceResult{Run: run, Synthetic: true, Pairs: [][2]string{{"H1", "S1"}, {"H1", "S2"}, {"S2", "M1"}}}
	var events []workflow.Event
	var edges []workflow.Edge
	ref := func(code string) string {
		hash := sha256.Sum256([]byte(run + "/" + code))
		return uuid.UUID(hash[:16]).String()
	}
	sessions := map[string]string{}
	add := func(code, session, protocol, src, action, origin string, signals ...string) {
		id := ref(code)
		e := workflow.Event{ID: id, Protocol: protocol, Session: ref("session/" + session), Sequence: 1, Received: float64(1767690000 + len(events)*60), Action: action, Signals: signals, EvidenceSource: "event"}
		sessions[code] = e.Session
		if session != code {
			e.Sequence = 2
		}
		if code == "M1" {
			e.Failure = "receipt_unavailable"
		}
		events = append(events, e)
		if origin != "" {
			edges = append(edges, workflow.Edge{OriginEvent: ref(origin), OriginSession: sessions[origin], DestinationEvent: id, DestinationSession: e.Session, Destination: protocol, Association: "verified_reference"})
		}
		row := practiceEvent{ID: id, Session: e.Session, Ref: code, Origin: origin, Protocol: protocol, Source: src, Operation: action}
		if code != "M1" {
			asset := "asset-po-104"
			if code == "S1" {
				asset = "asset-po-208"
			}
			digest := func(key string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(run+"/"+key))) }
			row.Business = &casework.BusinessProof{
				Site: "training", Asset: asset, Generation: 1, Revision: 1, State: "approved",
				InventorySHA256: digest("inventory"), SourceEvent: digest(asset),
				EffectiveMS: 1767686400000, SnapshotMS: int64(e.Received) * 1000, ReplyStatus: 200,
			}
		}
		result.Events = append(result.Events, row)
	}
	add("H1", "H1", "http", "A", job.Open, "", job.Offered)
	add("H2", "H1", "http", "A", job.Preview, "", job.SSHOffered)
	add("S1", "S1", "ssh", "A", job.Open, "", job.Offered)
	add("S2", "S2", "ssh", "B", job.Open, "H2", job.SSHJoined)
	add("S3", "S2", "ssh", "B", job.Preview, "", job.MCPOffered)
	add("M1", "M1", "mcp", "B", job.Receipt, "")
	if len(answers) == 0 {
		return result
	}
	result.Tasks = workflow.Build(events, edges, nil)
	// Only the anchor's verified task enters the case. Other tasks and the
	// unconfirmed receipt stay in the exercise as contrasting evidence.
	snap := casework.Snapshot{Case: casework.Case{ID: ref("practice-case"), Anchor: ref("H1"), Revision: 1, Created: int64(events[0].Received) * 1000}}
	byEvent := map[string]*casework.BusinessProof{}
	for _, row := range result.Events {
		byEvent[row.ID] = row.Business
	}
	for _, task := range result.Tasks {
		if task.ID != sessions["H1"] {
			continue
		}
		for _, e := range task.Events {
			fact := casework.ProjectEvent(e.ID, e.Session, e.Protocol, e.Sequence, int64(e.Received)*1000, e.Action, e.Signals)
			fact.Business = byEvent[e.ID]
			snap.Facts = append(snap.Facts, fact)
		}
		for _, e := range task.Edges {
			if e.Association == "verified_reference" {
				snap.Edges = append(snap.Edges, casework.Edge{Origin: e.OriginEvent, Destination: e.DestinationEvent})
			}
		}
	}
	snap.Gaps = []casework.Gap{{Code: "handoff_destination_missing", Event: ref("S3")}}
	snap.Findings = casework.Evaluate(snap.Facts, snap.Edges, snap.Gaps)
	result.Case = &snap
	result.Summary = caseSummary(snap)
	roots := map[string]string{}
	for _, task := range result.Tasks {
		for _, e := range task.Events {
			roots[e.ID] = task.ID
		}
	}
	for i, pair := range result.Pairs {
		a, b := roots[ref(pair[0])], roots[ref(pair[1])]
		expected := "unknown"
		if a != "" && b != "" {
			expected = "separate"
			if a == b {
				expected = "linked"
			}
		}
		result.Solutions = append(result.Solutions, expected)
		if answers[i] != expected {
			result.Errors++
		}
	}
	return result
}

func (s *Server) training(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var in trainingRequest
	if !api.DecodeJSON(w, r, &in, 4<<20) {
		return
	}
	switch in.Action {
	case "start":
		api.JSON(w, 200, practice(uuid.NewString(), nil))
	case "grade":
		if !casework.ValidID(in.Run) || len(in.Answers) != 3 || slices.ContainsFunc(in.Answers, func(x string) bool { return !slices.Contains([]string{"linked", "separate", "unknown"}, x) }) {
			api.Error(w, 422, "invalid_practice")
			return
		}
		api.JSON(w, 200, practice(in.Run, in.Answers))
	case "timeline_register", "timeline_open", "timeline_answer", "timeline_report":
		s.timelineTrial(w, r, in)
	case "register", "compare":
		s.productStudy(w, r, in)
	default:
		api.Error(w, 422, "invalid_training_action")
	}
}

func (s *Server) productStudy(w http.ResponseWriter, r *http.Request, in trainingRequest) {
	ctx := r.Context()
	verify := func(digest string) (bool, error) {
		b := in.Proofs[digest]
		sum := sha256.Sum256(b)
		return len(b) > 0 && hex.EncodeToString(sum[:]) == digest, nil
	}
	var result study.ProductComparison
	var err error
	if in.Action == "register" {
		if in.Register != "" || in.Responses != "" || in.Pin != "" {
			api.Error(w, 422, "register_before_observation")
			return
		}
		result, err = study.RegisterProducts([]byte(in.Plan), []byte(in.Truth), verify)
	} else {
		result, err = study.CompareProducts([]byte(in.Plan), []byte(in.Truth), []byte(in.Register), []byte(in.Responses), in.Pin, verify)
	}
	if err != nil {
		api.Error(w, 422, "invalid_comparison_or_proof")
		return
	}
	pin := result.InputSHA256["plan"]
	err = s.Store.Write(ctx, func(tx *sql.Tx) error {
		if in.Action == "compare" {
			var registered bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM audit WHERE action='product_study_register' AND json_extract(detail,'$.plan_sha256')=?)`, pin).Scan(&registered); err != nil {
				return err
			}
			if !registered {
				return store.ErrStateConflict
			}
		}
		return s.Store.Audit(ctx, tx, "product_study_"+in.Action, map[string]any{"plan_sha256": pin, "inputs": result.InputSHA256, "scope": result.Scope, "pairs": result.Pairs, "gate": result.Gate})
	})
	if err != nil {
		s.operationsError(w, err)
		return
	}
	api.JSON(w, 200, result)
}
