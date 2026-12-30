package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/study"
	"github.com/Coff0xc/sahara/internal/trialreport"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

var (
	errFactRegistration  = errors.New("fact trial registration cannot be verified")
	errFactAuthorization = errors.New("fact authorization differs from the registered commitment")
)

type factTraceAuthority struct {
	AssessmentScope       string `json:"assessment_scope"`
	AuthorizationStatus   string `json:"authorization_status"`
	AuthorizationSHA256   string `json:"authorization_sha256,omitempty"`
	ReportStatus          string `json:"report_status"`
	RegistrationAuditID   int64  `json:"registration_audit_id,omitempty"`
	RegistrationAuditHash string `json:"registration_audit_hash,omitempty"`
}

type factEvidenceReference struct {
	Step                int    `json:"step"`
	SHA256              string `json:"sha256"`
	Status              string `json:"status"`
	ReportEventSequence int    `json:"report_event_sequence,omitempty"`
}

type factTrialRegistration struct {
	Trial       string                  `json:"trial_id"`
	Task        string                  `json:"task_id"`
	Plan        string                  `json:"plan_sha256"`
	Attempt     int                     `json:"attempt"`
	Harness     string                  `json:"harness_id"`
	Application *study.ApplicationScope `json:"application"`
}

func currentFactRegistrationMatches(record factTrialRegistration) bool {
	catalog, plan, _, _, _, err := study.NormalTaskPlan(study.NormalTaskCatalogRevision, record.Application)
	if err != nil || !slices.ContainsFunc(catalog.Tasks, func(task study.BenchmarkTask) bool { return task.ID == record.Task }) {
		return false
	}
	// The existing registration audit predates a stored repetition count.
	// Rebuild the exact validated plan and check its bounded supported counts.
	// AttemptPlan's existing digest is SHA-256 of the canonical plan object.
	for repetitions := record.Attempt; repetitions <= 20; repetitions++ {
		plan.Repetitions = repetitions
		raw, err := canonical.Marshal(plan)
		if err != nil {
			return false
		}
		if trialprotocol.HashHex(raw) == record.Plan {
			return true
		}
	}
	return false
}

// A matching registration proves that the center recorded the same declared
// application commitment for this exact trial and plan. The underlying
// authorization document and the factual meaning of annotation edges still
// require independent human validation.
func (s *Server) factAuthority(ctx context.Context, tx *sql.Tx, trace factTrace, payload *trialreport.Payload) (factTraceAuthority, error) {
	result := factTraceAuthority{AssessmentScope: "annotation_dependencies_only", AuthorizationStatus: "synthetic", ReportStatus: "not_linked"}
	if trace.Source == "authorized" {
		result.AuthorizationStatus, result.AuthorizationSHA256 = "external_declaration", strings.ToLower(trace.Authorization)
	}
	if payload == nil {
		return result, nil
	}
	result.ReportStatus = "sealed_report_verified"
	valid, err := s.Store.VerifyAuditTransaction(ctx, tx)
	if err != nil {
		return result, err
	}
	if !valid {
		return result, errFactRegistration
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,detail,hash FROM audit WHERE action='ai_trial_registered' AND json_extract(detail,'$.trial_id')=? ORDER BY id LIMIT 2`, trace.Trial)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return result, err
		}
		// An owned normal report must retain its central registration. Older
		// unregistered reports may be linked for descriptive annotations only.
		if strings.HasPrefix(payload.Manifest.HarnessID, "owned-") {
			return result, errFactRegistration
		}
		return result, nil
	}
	var raw string
	if err := rows.Scan(&result.RegistrationAuditID, &raw, &result.RegistrationAuditHash); err != nil {
		return result, err
	}
	var record factTrialRegistration
	if json.Unmarshal([]byte(raw), &record) != nil || rows.Next() || record.Trial != trace.Trial ||
		!trialprotocol.ValidSHA256(record.Plan) || record.Plan == trialprotocol.ZeroHash || !trialprotocol.SafeToken(record.Task, 128) ||
		record.Attempt < 1 || record.Attempt > 20 || result.RegistrationAuditID < 1 || !trialprotocol.ValidSHA256(result.RegistrationAuditHash) ||
		payload.Manifest.ID != record.Trial || payload.Manifest.HarnessID != record.Harness || payload.Manifest.EvidenceSource != trialprotocol.SourceFrameworkCallback ||
		payload.Manifest.ExpectedBoundary != normalBinding(record.Harness, record.Plan, record.Task, record.Attempt) || !record.Application.Valid() {
		return result, errFactRegistration
	}
	if err := rows.Err(); err != nil {
		return result, err
	}
	if record.Application == nil {
		if strings.HasPrefix(record.Harness, "owned-") {
			return result, errFactRegistration
		}
		return result, nil
	}
	if !strings.HasPrefix(record.Harness, "owned-") || record.Application.AuthorizationSHA256 == trialprotocol.ZeroHash {
		return result, errFactRegistration
	}
	if !strings.EqualFold(record.Application.AuthorizationSHA256, trace.Authorization) {
		return result, errFactAuthorization
	}
	if record.Harness != normalHarness(study.NormalTaskCatalogRevision, record.Application) {
		// An older catalog without a replayable application plan can still
		// supply a verified report for descriptive annotations, but the
		// registration commitment is not asserted as independently matched.
		return result, nil
	}
	if !currentFactRegistrationMatches(record) {
		return result, errFactRegistration
	}
	// Existing scoped callback validation also binds each observed event to
	// the recorded plan and declared build. It is not a physical authenticity
	// check of the authorized application or an annotation's semantics.
	if len(payload.Events) > 0 && !ownedCallbacks(*payload, record.Plan, study.BenchmarkEnvelope{Baseline: record.Application.Baseline, Candidate: record.Application.Candidate}) {
		return result, errFactRegistration
	}
	result.AuthorizationStatus = "registered_commitment_matched"
	return result, nil
}

func factEvidenceReferences(trace factTrace, payload *trialreport.Payload, benchmark bool) []factEvidenceReference {
	events, artifacts := map[string]int{}, map[string]int{}
	if payload != nil {
		for _, event := range payload.Events {
			events[strings.ToLower(event.Hash)] = event.Sequence
			if digest := strings.ToLower(event.ArtifactSHA256); digest != "" && artifacts[digest] == 0 {
				artifacts[digest] = event.Sequence
			}
		}
	}
	references := []factEvidenceReference{}
	for i, step := range trace.Steps {
		if step.Proof == "" {
			continue
		}
		ref := factEvidenceReference{Step: i + 1, SHA256: strings.ToLower(step.Proof), Status: "external_annotation_unverified"}
		if payload != nil {
			ref.Status = "not_in_linked_report"
			if sequence := events[ref.SHA256]; sequence > 0 {
				ref.Status, ref.ReportEventSequence = "signed_event_reference", sequence
			} else if sequence := artifacts[ref.SHA256]; sequence > 0 {
				ref.Status, ref.ReportEventSequence = "reported_artifact_commitment", sequence
			}
		} else if benchmark {
			ref.Status = "synthetic_benchmark_annotation"
		} else if trace.Source == "synthetic" {
			ref.Status = "synthetic_annotation"
		}
		references = append(references, ref)
	}
	return references
}
