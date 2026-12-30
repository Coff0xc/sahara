package store

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/risk"
	"github.com/Coff0xc/sahara/internal/workflow"
	"github.com/google/uuid"
)

const maxSiteCases = 10000

const caseSchema = `
CREATE TABLE IF NOT EXISTS investigation_cases (
 id TEXT PRIMARY KEY, anchor_event TEXT NOT NULL UNIQUE, anchor_session TEXT NOT NULL,
 revision INTEGER NOT NULL CHECK(revision>=1), created_ms INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS investigation_case_reviews (
 case_id TEXT NOT NULL REFERENCES investigation_cases(id), operation_id TEXT NOT NULL,
 revision INTEGER NOT NULL, request TEXT NOT NULL, receipt TEXT NOT NULL,
 PRIMARY KEY(case_id,operation_id), UNIQUE(case_id,revision)
);
CREATE TABLE IF NOT EXISTS investigation_case_advisories (
 case_id TEXT NOT NULL REFERENCES investigation_cases(id), sample_id TEXT NOT NULL,
 classification TEXT NOT NULL, payload TEXT NOT NULL, first_ms INTEGER NOT NULL, last_ms INTEGER NOT NULL,
 PRIMARY KEY(case_id,sample_id)
);
CREATE TABLE IF NOT EXISTS investigation_case_advisory_events (
 case_id TEXT NOT NULL, sample_id TEXT NOT NULL, event_id TEXT NOT NULL,
 PRIMARY KEY(case_id,sample_id,event_id),
 FOREIGN KEY(case_id,sample_id) REFERENCES investigation_case_advisories(case_id,sample_id)
);`

type CaseReviewInput struct {
	Operation    string `json:"operation_id"`
	Expected     int    `json:"expected_revision"`
	Action       string `json:"action"`
	Event        string `json:"event_id,omitempty"`
	Reason       string `json:"reason"`
	Withdraws    string `json:"withdraws,omitempty"`
	Decoy        string `json:"decoy_id,omitempty"`
	DecoyVersion int    `json:"expected_decoy_version,omitempty"`
}

func (input CaseReviewInput) Valid() bool {
	if !casework.ValidID(input.Operation) || input.Expected < 1 || input.Expected > casework.MaxRevisions+1 {
		return false
	}
	switch input.Action {
	case "associate":
		return casework.ValidID(input.Event) && input.Withdraws == "" && input.Decoy == "" && input.DecoyVersion == 0 &&
			slices.Contains([]string{"material_overlap", "corroborated_sequence", "possible_common_context"}, input.Reason)
	case "withdraw":
		return casework.ValidID(input.Withdraws) && input.Event == "" && input.Decoy == "" && input.DecoyVersion == 0 &&
			slices.Contains([]string{"shared_infrastructure", "independent_activity", "insufficient_evidence"}, input.Reason)
	case "revoke_decoy":
		return casework.ValidID(input.Event) && casework.ValidID(input.Decoy) && input.Withdraws == "" && input.DecoyVersion > 0 &&
			slices.Contains([]string{"decoy_exposure", "end_of_exercise"}, input.Reason)
	}
	return false
}

func (value *Store) OpenCase(ctx context.Context, anchor string) (casework.Case, error) {
	record := casework.Case{Anchor: anchor, Revision: 1, Created: time.Now().UnixMilli()}
	err := value.Write(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT id,revision,created_ms FROM investigation_cases WHERE anchor_event=?`, anchor).
			Scan(&record.ID, &record.Revision, &record.Created)
		if err == nil {
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var session string
		if err := tx.QueryRowContext(ctx, `SELECT session_id FROM events WHERE id=?`, anchor).Scan(&session); err != nil {
			return caseMissing(err)
		}
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM investigation_cases`).Scan(&count); err != nil {
			return err
		}
		if count >= maxSiteCases {
			return ErrOperationCapacity
		}
		record.ID = uuid.NewString()
		_, err = tx.ExecContext(ctx, `INSERT INTO investigation_cases(id,anchor_event,anchor_session,revision,created_ms) VALUES(?,?,?,?,?)`,
			record.ID, anchor, session, record.Revision, record.Created)
		if err != nil {
			return err
		}
		return value.Audit(ctx, tx, "case_opened", map[string]any{"case_id": record.ID, "event_id": anchor})
	})
	return record, err
}

func (value *Store) Cases(ctx context.Context, anchor string) ([]casework.Case, error) {
	records := []casework.Case{}
	err := value.Read(ctx, func(tx *sql.Tx) error {
		query := "SELECT id,anchor_event,revision,created_ms FROM investigation_cases"
		args := []any{}
		if anchor != "" {
			query += " WHERE anchor_event=?"
			args = append(args, anchor)
		}
		rows, err := tx.QueryContext(ctx, query+" ORDER BY created_ms DESC,id LIMIT 100", args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var record casework.Case
			if err := rows.Scan(&record.ID, &record.Anchor, &record.Revision, &record.Created); err != nil {
				return err
			}
			records = append(records, record)
		}
		return rows.Err()
	})
	return records, err
}

func caseRecord(ctx context.Context, tx *sql.Tx, id string) (casework.Case, string, error) {
	record := casework.Case{ID: id}
	var session string
	err := tx.QueryRowContext(ctx, `SELECT anchor_event,anchor_session,revision,created_ms FROM investigation_cases WHERE id=?`, id).
		Scan(&record.Anchor, &session, &record.Revision, &record.Created)
	return record, session, caseMissing(err)
}

func caseMissing(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrOperationMissing
	}
	return err
}

func caseReviews(ctx context.Context, tx *sql.Tx, id string) ([]casework.Review, error) {
	rows, err := tx.QueryContext(ctx, `SELECT receipt FROM investigation_case_reviews WHERE case_id=? ORDER BY revision`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	reviews := []casework.Review{}
	for rows.Next() {
		var raw string
		var review casework.Review
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &review); err != nil {
			return nil, err
		}
		reviews = append(reviews, review)
	}
	return reviews, rows.Err()
}

func (value *Store) ReviewCase(ctx context.Context, id string, input CaseReviewInput) (casework.Review, error) {
	receipt := casework.Review{ID: input.Operation, Action: input.Action, Event: input.Event,
		Withdraws: input.Withdraws, Decoy: input.Decoy, Reason: input.Reason}
	request, err := json.Marshal(input)
	if err != nil {
		return receipt, err
	}
	err = value.Write(ctx, func(tx *sql.Tx) error {
		var oldRequest, oldReceipt string
		err := tx.QueryRowContext(ctx, `SELECT request,receipt FROM investigation_case_reviews WHERE case_id=? AND operation_id=?`, id, input.Operation).
			Scan(&oldRequest, &oldReceipt)
		if err == nil {
			if oldRequest != string(request) {
				return ErrStateConflict
			}
			return json.Unmarshal([]byte(oldReceipt), &receipt)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		record, _, err := caseRecord(ctx, tx, id)
		if err != nil {
			return err
		}
		if input.Expected != record.Revision {
			return ErrStateConflict
		}
		if record.Revision > casework.MaxRevisions {
			return ErrOperationCapacity
		}
		reviews, err := caseReviews(ctx, tx, id)
		if err != nil {
			return err
		}
		// Preserve a revision for each active grouped link, including when
		// unrelated single-event reviews race with a future split.
		if record.Revision > casework.MaxRevisions/2 {
			var reserved int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM investigation_case_reviews a
 WHERE a.case_id=? AND a.operation_id<>? AND json_extract(a.request,'$.source_case') IS NOT NULL
 AND json_extract(a.receipt,'$.action')='associate'
 AND NOT EXISTS(SELECT 1 FROM investigation_case_reviews w WHERE w.case_id=a.case_id AND json_extract(w.receipt,'$.withdraws')=a.operation_id)`, id, input.Withdraws).Scan(&reserved); err != nil {
				return err
			}
			if record.Revision+reserved > casework.MaxRevisions {
				return ErrOperationCapacity
			}
		}
		if err := value.applyCaseReview(ctx, tx, record, input, reviews, &receipt); err != nil {
			return err
		}
		return value.appendCaseReview(ctx, tx, record, input, request, &receipt)
	})
	return receipt, err
}

func (value *Store) appendCaseReview(ctx context.Context, tx *sql.Tx, record casework.Case, input CaseReviewInput, request []byte, receipt *casework.Review) error {
	id := record.ID
	receipt.Revision, receipt.At = record.Revision+1, time.Now().UnixMilli()
	content, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO investigation_case_reviews(case_id,operation_id,revision,request,receipt) VALUES(?,?,?,?,?)`,
		id, input.Operation, receipt.Revision, string(request), string(content)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE investigation_cases SET revision=? WHERE id=?`, receipt.Revision, id); err != nil {
		return err
	}
	return value.Audit(ctx, tx, "case_"+receipt.Action, map[string]any{"case_id": id, "revision": receipt.Revision, "receipt": receipt})
}

func activeCaseAssociations(reviews []casework.Review) map[string]string {
	active := make(map[string]string)
	for _, review := range reviews {
		switch review.Action {
		case "associate":
			active[review.ID] = review.Event
		case "withdraw":
			delete(active, review.Withdraws)
		}
	}
	return active
}

func (value *Store) applyCaseReview(ctx context.Context, tx *sql.Tx, record casework.Case, input CaseReviewInput, reviews []casework.Review, receipt *casework.Review) error {
	switch input.Action {
	case "associate":
		if input.Event == record.Anchor {
			return ErrStateConflict
		}
		for _, event := range activeCaseAssociations(reviews) {
			if event == input.Event {
				return ErrStateConflict
			}
		}
		var exists int
		return caseMissing(tx.QueryRowContext(ctx, `SELECT 1 FROM events WHERE id=?`, input.Event).Scan(&exists))
	case "withdraw":
		if activeCaseAssociations(reviews)[input.Withdraws] == "" {
			return ErrOperationMissing
		}
		return nil
	case "revoke_decoy":
		snapshot, err := caseSnapshot(ctx, tx, record.ID)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(snapshot.Facts, func(fact casework.Fact) bool { return fact.ID == input.Event }) {
			return ErrOperationMissing
		}
		var evidence int
		err = tx.QueryRowContext(ctx, `SELECT 1 FROM decoys d WHERE d.id=? AND (
 EXISTS(SELECT 1 FROM decoy_hits h WHERE h.event_id=? AND h.decoy_id=d.id AND h.generation=d.version)
 OR EXISTS(SELECT 1 FROM decoy_publication_events p WHERE p.event_id=? AND p.decoy_id=d.id AND p.generation=d.version)
 )`, input.Decoy, input.Event, input.Event).Scan(&evidence)
		if err != nil {
			return caseMissing(err)
		}
		if err := value.changeDecoyTx(ctx, tx, input.Decoy, "revoke", input.DecoyVersion); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT version FROM decoys WHERE id=? AND status='revoked'`, input.Decoy).Scan(&receipt.DecoyVersion)
	}
	return ErrStateConflict
}

func (value *Store) ReadCase(ctx context.Context, id string) (casework.Snapshot, error) {
	var snapshot casework.Snapshot
	err := value.Write(ctx, func(tx *sql.Tx) error {
		var err error
		snapshot, err = caseSnapshot(ctx, tx, id)
		if err != nil {
			return err
		}
		return value.Audit(ctx, tx, "case_read", map[string]any{"case_id": id, "revision": snapshot.Case.Revision})
	})
	return snapshot, err
}

func (value *Store) ExportCase(ctx context.Context, id string, key ed25519.PrivateKey) (casework.Bundle, error) {
	var bundle casework.Bundle
	err := value.Write(ctx, func(tx *sql.Tx) error {
		snapshot, err := caseSnapshot(ctx, tx, id)
		if err != nil {
			return err
		}
		snapshot.Checkpoints, err = caseCheckpoints(ctx, tx, snapshot.Facts)
		if err != nil {
			return err
		}
		bundle, err = casework.Sign(snapshot, key)
		if err != nil {
			return err
		}
		return value.Audit(ctx, tx, "case_exported", map[string]any{
			"case_id": id, "revision": snapshot.Case.Revision, "key_id": bundle.KeyID, "snapshot_sha256": bundle.Digest,
		})
	})
	return bundle, err
}

type observedCaseEdge struct {
	casework.Edge
	destination string
}

func caseSnapshot(ctx context.Context, tx *sql.Tx, id string) (casework.Snapshot, error) {
	record, root, err := caseRecord(ctx, tx, id)
	if err != nil {
		return casework.Snapshot{}, err
	}
	reviews, err := caseReviews(ctx, tx, id)
	if err != nil {
		return casework.Snapshot{}, err
	}
	snapshot := casework.Snapshot{Case: record, Facts: []casework.Fact{}, Related: []casework.Fact{}, Edges: []casework.Edge{}, Gaps: []casework.Gap{}, Reviews: reviews}
	sessions := []string{root}
	seen := map[string]bool{}
	gaps := map[casework.Gap]bool{}
	addGap := func(gap casework.Gap) { gaps[gap] = true }
	edges := map[observedCaseEdge]bool{}
	facts := map[string]casework.Fact{}
	for index := 0; index < len(sessions); index++ {
		session := sessions[index]
		if err := scanCaseSession(ctx, tx, session, record.Anchor, facts, addGap); err != nil {
			return snapshot, err
		}
		links, err := caseLinks(ctx, tx, session)
		if err != nil {
			return snapshot, err
		}
		if len(links) > casework.MaxEvents {
			addGap(casework.Gap{Code: "graph_limit"})
			links = links[:casework.MaxEvents]
		}
		for _, link := range links {
			if link.edge.Destination == "" {
				addGap(casework.Gap{Code: "handoff_destination_missing", Event: link.edge.Origin})
				continue
			}
			edges[link.edge] = true
			for _, related := range []string{link.fromSession, link.toSession} {
				if related != "" && !seen[related] && !slices.Contains(sessions, related) {
					if len(sessions) == casework.MaxSessions {
						addGap(casework.Gap{Code: "graph_limit"})
						continue
					}
					sessions = append(sessions, related)
				}
			}
		}
		seen[session] = true
	}
	if facts[record.Anchor].ID == "" {
		addGap(casework.Gap{Code: "anchor_missing", Event: record.Anchor})
	}
	// Review references stay in the history after withdrawal. Preserve the
	// original decision without retaining the withdrawn peer's evidence.
	related := make(map[string]bool)
	active := activeCaseAssociations(reviews)
	for _, review := range reviews {
		if review.Event == "" || facts[review.Event].ID != "" || related[review.Event] {
			continue
		}
		if active[review.ID] == review.Event {
			fact, err := readRelatedCaseFact(ctx, tx, review.Event, addGap)
			if err == nil {
				snapshot.Related = append(snapshot.Related, fact)
				related[fact.ID] = true
				delete(gaps, casework.Gap{Code: "review_evidence_unavailable", Event: fact.ID})
				continue
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return snapshot, err
			}
		}
		addGap(casework.Gap{Code: "review_evidence_unavailable", Event: review.Event})
	}
	destinationCount := map[string]int{}
	for edge := range edges {
		if to := facts[edge.Destination]; to.ID != "" {
			destinationCount[to.Session]++
		}
	}
	joined := map[string]bool{}
	for edge := range edges {
		from, to := facts[edge.Origin], facts[edge.Destination]
		switch {
		case from.ID == "" && to.ID != "":
			addGap(casework.Gap{Code: "handoff_origin_missing", Event: edge.Destination})
		case to.ID == "" && from.ID != "":
			addGap(casework.Gap{Code: "handoff_destination_missing", Event: edge.Origin})
		case from.ID == "" || to.ID == "":
			addGap(casework.Gap{Code: "graph_limit"})
		case from.Session == to.Session || destinationCount[to.Session] != 1 || to.Protocol != edge.destination ||
			!slices.Contains(from.Stages, workflow.Issuance) || !slices.Contains(to.Stages, workflow.Redemption):
			addGap(casework.Gap{Code: "handoff_inconsistent", Event: edge.Destination})
		default:
			snapshot.Edges = append(snapshot.Edges, edge.Edge)
			joined[to.ID] = true
		}
	}
	for _, fact := range facts {
		snapshot.Facts = append(snapshot.Facts, fact)
		if slices.Contains(fact.Stages, workflow.Redemption) && !joined[fact.ID] {
			addGap(casework.Gap{Code: "handoff_origin_missing", Event: fact.ID})
		}
	}
	for gap := range gaps {
		snapshot.Gaps = append(snapshot.Gaps, gap)
	}
	slices.SortFunc(snapshot.Facts, func(a, b casework.Fact) int {
		if a.Received == b.Received {
			return strings.Compare(a.ID, b.ID)
		}
		if a.Received < b.Received {
			return -1
		}
		return 1
	})
	slices.SortFunc(snapshot.Edges, func(a, b casework.Edge) int {
		if a.Origin == b.Origin {
			return strings.Compare(a.Destination, b.Destination)
		}
		return strings.Compare(a.Origin, b.Origin)
	})
	slices.SortFunc(snapshot.Gaps, func(a, b casework.Gap) int {
		return strings.Compare(a.Code+":"+a.Event+":"+a.Session, b.Code+":"+b.Event+":"+b.Session)
	})
	snapshot.Findings = casework.Evaluate(snapshot.Facts, snapshot.Edges, snapshot.Gaps)
	return snapshot, nil
}

// Only built-in template names may enter case exports, never operator labels.
var caseScenarioVersion = func() *regexp.Regexp {
	domains := job.Domains()
	names := make([]string, len(domains))
	for i, domain := range domains {
		names[i] = regexp.QuoteMeta(domain.Name)
	}
	return regexp.MustCompile(`^(job-v1|(?:` + strings.Join(names, "|") + `)(?:-[0-9a-f]{12})?@[1-9][0-9]{0,8})$`)
}()

const caseFactQuery = `SELECT e.id,e.session_id,s.transport,e.seq,CAST(e.created*1000 AS INTEGER),e.target,e.signals,
 COALESCE(r.decision,''), v.event_id IS NOT NULL,
 e.response
 FROM events e JOIN sessions s ON s.id=e.session_id
 LEFT JOIN event_risk r ON r.event_id=e.id LEFT JOIN event_evidence v ON v.event_id=e.id`

type caseFactScanner interface{ Scan(...any) error }

func scanCaseFact(row caseFactScanner, addGap func(casework.Gap)) (casework.Fact, error) {
	var id, session, protocol, target, signals, riskJSON, response string
	var sequence int
	var received int64
	var sealed bool
	if err := row.Scan(&id, &session, &protocol, &sequence, &received, &target, &signals, &riskJSON, &sealed, &response); err != nil {
		return casework.Fact{}, err
	}
	var decoded []string
	if err := json.Unmarshal([]byte(signals), &decoded); err != nil {
		return casework.Fact{}, err
	}
	fact := casework.ProjectEvent(id, session, protocol, sequence, received, target, decoded)
	var reply model.Reply
	if json.Unmarshal([]byte(response), &reply) == nil && caseScenarioVersion.MatchString(reply.ScenarioVersion) {
		fact.ScenarioVersion = reply.ScenarioVersion
		if object, found := job.ReadObject(reply.Body); found && fact.Protocol != "unknown" {
			fact.Business = casework.ProjectBusiness(object, received, reply.Status)
		}
	}
	decision, err := DecodeRisk(riskJSON)
	if err != nil {
		return casework.Fact{}, err
	}
	if decision != nil {
		setCaseDecision(&fact, *decision)
	}
	if fact.Decision == "unknown" && slices.Contains(fact.Stages, workflow.Denial) {
		addGap(casework.Gap{Code: "permission_decision_missing", Event: id})
	}
	if !sealed {
		addGap(casework.Gap{Code: "sealed_excerpt_unavailable", Event: id})
	}
	return fact, nil
}

func readRelatedCaseFact(ctx context.Context, tx *sql.Tx, event string, addGap func(casework.Gap)) (casework.Fact, error) {
	return scanCaseFact(tx.QueryRowContext(ctx, caseFactQuery+` WHERE e.id=?`, event), func(gap casework.Gap) {
		if gap.Code == "sealed_excerpt_unavailable" {
			addGap(gap)
		}
	})
}

func scanCaseSession(ctx context.Context, tx *sql.Tx, session, anchor string, facts map[string]casework.Fact, addGap func(casework.Gap)) error {
	var steps int
	err := tx.QueryRowContext(ctx, `SELECT steps FROM sessions WHERE id=?`, session).Scan(&steps)
	if errors.Is(err, sql.ErrNoRows) {
		addGap(casework.Gap{Code: "retained_session_missing", Session: session})
		return nil
	}
	if err != nil {
		return err
	}
	remaining := casework.MaxEvents - len(facts)
	// Read the anchor before paging so it remains available even when it is
	// the final event in a session that exceeds the export budget.
	if facts[anchor].ID == "" {
		fact, err := scanCaseFact(tx.QueryRowContext(ctx, caseFactQuery+` WHERE e.id=? AND e.session_id=?`, anchor, session), addGap)
		if err == nil {
			facts[anchor] = fact
			remaining--
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	rows, err := tx.QueryContext(ctx, caseFactQuery+` WHERE e.session_id=? ORDER BY e.seq LIMIT ?`, session, remaining+2)
	if err != nil {
		return err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		fact, err := scanCaseFact(rows, addGap)
		if err != nil {
			return err
		}
		count++
		if fact.Sequence != count {
			addGap(casework.Gap{Code: "sequence_missing", Session: session})
		}
		if facts[fact.ID].ID != "" {
			continue
		}
		if remaining == 0 {
			addGap(casework.Gap{Code: "event_limit", Session: session})
			return nil
		}
		facts[fact.ID] = fact
		remaining--
	}
	if count < steps {
		addGap(casework.Gap{Code: "sequence_missing", Session: session})
	}
	return rows.Err()
}

func setCaseDecision(fact *casework.Fact, decision risk.Decision) {
	if decision.Source != "center_event" || decision.Version != risk.Version || decision.EventID != fact.ID {
		return
	}
	fact.RiskVersion = decision.Version
	if slices.Contains([]string{"low", "medium", "high"}, decision.Level) {
		fact.Risk = decision.Level
	}
	switch decision.Reason {
	case "validated_write_denied":
		if decision.Outcome == "rejected_unchanged" && decision.Level == "high" {
			fact.Decision = decision.Reason
		}
	case "no_validated_permission_violation", "read_only_action", "input_did_not_match", "service_unavailable",
		"diagnostic_receipt_followed", "planted_credential_used", "multiple_probe_indicators":
		fact.Decision = decision.Reason
	}
}

type caseSessionLink struct {
	edge        observedCaseEdge
	fromSession string
	toSession   string
}

func caseLinks(ctx context.Context, tx *sql.Tx, session string) ([]caseSessionLink, error) {
	rows, err := tx.QueryContext(ctx, `SELECT h.origin_event, h.redeemed_event, h.destination,
 COALESCE(source.session_id,''),COALESCE(destination.session_id,'')
 FROM (
  SELECT h.origin_event FROM events e JOIN workflow_handoffs h ON h.origin_event=e.id WHERE e.session_id=?1 AND h.redeemed_event<>''
  UNION
  SELECT h.origin_event FROM events e JOIN workflow_handoffs h ON h.redeemed_event=e.id WHERE e.session_id=?1
 ) ids JOIN workflow_handoffs h ON h.origin_event=ids.origin_event
 LEFT JOIN events source ON source.id=h.origin_event LEFT JOIN events destination ON destination.id=h.redeemed_event
 ORDER BY h.origin_event LIMIT ?2`, session, casework.MaxEvents+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	links := []caseSessionLink{}
	for rows.Next() {
		var link caseSessionLink
		if err := rows.Scan(&link.edge.Origin, &link.edge.Destination, &link.edge.destination, &link.fromSession, &link.toSession); err != nil {
			return nil, err
		}
		links = append(links, link)
	}
	return links, rows.Err()
}

func (value *Store) ShadowCases(ctx context.Context, samples []casework.ShadowSample) (casework.ShadowResult, error) {
	result := casework.ShadowResult{Version: casework.RuleVersion, LabelSource: casework.ShadowLabelSource,
		Observations: []casework.ShadowObservation{}}
	if !casework.ValidShadowSamples(samples) {
		return result, errors.New("invalid case shadow samples")
	}
	err := value.Read(ctx, func(tx *sql.Tx) error {
		for _, sample := range samples {
			snapshot, err := caseSnapshot(ctx, tx, sample.CaseID)
			if errors.Is(err, ErrOperationMissing) {
				result.RecordMissing(sample)
				continue
			}
			if err != nil {
				return err
			}
			if err := result.Record(sample, snapshot); err != nil {
				return err
			}
		}
		return nil
	})
	return result, err
}
