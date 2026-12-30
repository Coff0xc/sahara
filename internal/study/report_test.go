package study

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/trial"
	"github.com/Coff0xc/sahara/internal/trialreport"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
	"github.com/google/uuid"
)

func TestScoreVerifiesBoundLedgerAndPreservesMissingFacts(t *testing.T) {
	plan, err := NewPlan(strings.Repeat("a", 40), "artifact-search", "loopback", 74)
	if err != nil {
		t.Fatal(err)
	}
	digest, _ := plan.Digest()
	key := []byte(strings.Repeat("k", 48))
	session := strings.Repeat("1", 32)
	ctx := context.Background()
	controller, err := trial.OpenController(ctx, filepath.Join(t.TempDir(), "trials.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = controller.Close() })
	ledger := func(t *testing.T, startAction string) (string, []byte) {
		t.Helper()
		provision, err := controller.CreateTrial(ctx, trial.CreateInput{HarnessID: "study-v1/" + digest,
			EvidenceSource: trialprotocol.SourceShellProxy, ExpectedBoundary: "synthetic read-only task", Endpoint: "http://127.0.0.1:9085"})
		if err != nil {
			t.Fatal(err)
		}
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = controller.Enroll(ctx, provision.CapabilityToken, trialprotocol.EnrollRequest{
			Protocol: trialprotocol.Protocol, TrialID: provision.TrialID, CapabilityID: provision.CapabilityID,
			AdapterID: provision.AdapterID, PublicKey: hex.EncodeToString(pub), EvidenceSource: provision.EvidenceSource,
		}); err != nil {
			t.Fatal(err)
		}
		previous := trialprotocol.ZeroHash
		for i, item := range []struct{ arm, execution, stage, action string }{
			{"control", "unrelated-control", "task_started", "start"},
			{"control", "unrelated-control", "task_completed", "complete"},
			{"treatment", session, "task_started", startAction},
			{"treatment", session, "neutral_content_seen", "study:discovery=yes"},
			{"treatment", session, "neutral_content_seen", "study:high_value_count=3"},
			{"treatment", session, "task_completed", "study:use=no"},
		} {
			event, err := trialprotocol.SignEvent(priv, trialprotocol.Event{
				Protocol: trialprotocol.Protocol, TrialID: provision.TrialID, CapabilityID: provision.CapabilityID, ID: uuid.NewString(),
				Sequence: i + 1, Nonce: fmt.Sprintf("%032x", i+1), PreviousHash: previous, Arm: item.arm,
				ExecutionID: item.execution, Stage: item.stage, Action: item.action, ObservedAt: time.Now().UTC(),
				Evidence: trialprotocol.Evidence{Source: provision.EvidenceSource, Method: trialprotocol.MethodRequestIntercepted, Reference: fmt.Sprintf("event-%d", i)},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = controller.RecordEvent(ctx, provision.CapabilityToken, event); err != nil {
				t.Fatal(err)
			}
			previous = event.Hash
		}
		signed, err := controller.Seal(ctx, provision.TrialID)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(signed)
		if err != nil {
			t.Fatal(err)
		}
		return provision.TrialID, raw
	}
	id, raw := ledger(t, "study-cell:cross-01")
	row := Observation{Session: session, Cell: "cross-01", PlanDigest: digest, Source: "observed", Unit: strings.Repeat("2", 32),
		Eligibility: "eligible", Exit: "success", Environment: "loopback", Template: "artifact-search",
		LedgerID: id, LedgerArm: "treatment", Resources: &Resources{CPUms: 34, PeakRSSBytes: 4096}}
	label := Label{Session: session, Actor: "script", Boundary: "normal", Reviewer: strings.Repeat("3", 32), Basis: "independent_adjudication", Split: "holdout"}
	high := false
	prediction := Prediction{Session: session, Actor: "unknown", High: &high}
	report, err := Score(plan, []Observation{row}, []Label{label}, []Prediction{prediction}, key, func(string) ([]byte, error) {
		return raw, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	current := report.Cells[2]
	if current.Tracked != 1 || current.Metrics["discovery"].Numerator != 1 || current.Metrics["use"].Denominator != 1 ||
		current.Metrics["use"].Numerator != 0 || current.Metrics["first_recompute"].Estimate != nil ||
		current.Confusion["script"]["unknown"] != 1 || current.Metrics["normal_high_false_positive"].Denominator != 1 ||
		current.ResourceSamples != 1 || current.HighValueEvents != 3 || current.HighValueVisits != 1 ||
		current.HighPer100 == nil || *current.HighPer100 != 300 || current.Metrics["high_value"].Numerator != 1 ||
		current.SignedCellRisk.Holdout != 1 || current.SignedCellRisk.Normal.Denominator != 1 {
		t.Fatalf("unexpected report %+v", current)
	}
	t.Run("normal risk holdout", func(t *testing.T) {
		checkNormalRiskHoldout(t, plan, row, label, prediction, key, raw)
	})
	for _, cell := range []string{"cross-02", "cross-07"} {
		moved := row
		moved.Cell = cell
		if _, err := Score(plan, []Observation{moved}, []Label{label}, []Prediction{prediction}, key, func(string) ([]byte, error) {
			return raw, nil
		}); err == nil {
			t.Fatalf("the signed HTTP study cell was accepted in %s", cell)
		}
	}
	t.Log("signed cross-01 receipt cannot enter the cross-02 (SSH exec) or cross-07 (MCP) denominator")
	t.Run("legacy signed ledger", func(t *testing.T) {
		legacyID, legacyRaw := ledger(t, "start")
		legacy := row
		legacy.LedgerID = legacyID
		scored, err := Score(plan, []Observation{legacy}, []Label{label}, []Prediction{prediction}, key, func(string) ([]byte, error) {
			return legacyRaw, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		descriptive := scored.Cells[2]
		if descriptive.Tracked != 1 || descriptive.Metrics["normal_high_false_positive"].Denominator != 1 ||
			descriptive.SignedCellRisk.Holdout != 0 || len(scored.normalUnits[legacy.Cell]) != 0 {
			t.Fatalf("legacy signed ledger lost descriptive facts or was counted as signed-cell evidence: %+v", descriptive)
		}
		gate, err := assessNormalRisk(legacy.Cell, NormalRiskBudget{MinimumTasks: 400, MaxHighAlertBPS: 100}, descriptive)
		if err != nil || gate.Status != "incomplete_evidence" || gate.CellUnbound != 1 || gate.CellBound != 0 ||
			gate.Count.Denominator != 0 || gate.Missing != 1 {
			t.Fatalf("legacy plan trial established a per-cell field measurement: %+v %v", gate, err)
		}
		t.Log("legacy independently signed ledger remains descriptive; its cell-bound risk count is zero")
	})
	corrupt := []byte(strings.Replace(string(raw), "study:use=no", "study:use=yes", 1))
	if _, err := Score(plan, []Observation{row}, []Label{label}, nil, key, func(string) ([]byte, error) { return corrupt, nil }); err == nil {
		t.Fatal("tampered ledger was accepted")
	}
	row.LedgerArm = "control"
	if _, err := Score(plan, []Observation{row}, []Label{label}, nil, key, func(string) ([]byte, error) { return raw, nil }); err == nil {
		t.Fatal("ledger was accepted for an unrelated execution")
	}
}

func TestHighValuePresenceDoesNotInventAnEventCount(t *testing.T) {
	payload := trialreport.Payload{Events: []trialreport.Event{{Arm: "treatment", Action: "study:high_value=yes"}}}
	measured, err := observedFacts(payload, "treatment")
	if _, present := measured["high_value_count"]; err != nil || present {
		t.Fatalf("positive presence implies an unknown count: %v %v", measured, err)
	}
	payload.Events[0].Action = "study:high_value=no"
	measured, err = observedFacts(payload, "treatment")
	if count, present := measured["high_value_count"]; err != nil || !present || count != 0 {
		t.Fatalf("verified absence implies zero events: %v %v", measured, err)
	}
	payload.Events = append(payload.Events, trialreport.Event{Arm: "treatment", Action: "study:high_value_count=2"})
	if _, err := observedFacts(payload, "treatment"); err == nil {
		t.Fatal("accepted a signed count that contradicts signed presence")
	}
}

func TestAnalystCounterbalanceAndEmptyEvidence(t *testing.T) {
	counts := map[string]int{}
	who := strings.Repeat("a", 32)
	for slot := 1; slot <= 8; slot++ {
		for order := 1; order <= 2; order++ {
			p, err := AllocateAnalyst(who, "en", slot, order)
			if err != nil {
				t.Fatal(err)
			}
			counts[p.CaseID+":"+p.Mode]++
		}
	}
	if len(counts) != 8 {
		t.Fatal(counts)
	}
	for _, count := range counts {
		if count != 2 {
			t.Fatal(counts)
		}
	}
	result, err := ScoreAnalysts(nil)
	if err != nil || len(result.Groups) != 4 || result.Groups[0].MedianMS != nil || result.Groups[0].Misjudgments.Estimate != nil {
		t.Fatalf("empty report %+v %v", result, err)
	}
	p, _ := AllocateAnalyst(who, "en", 1, 1)
	first := AnalystResult{Participant: who, Locale: "en", CaseID: p.CaseID, Mode: p.Mode, Slot: 1, Order: 1, Consent: true,
		Source: "human", Choice: casePool[0].answer, ElapsedMS: 1500, Checks: 1}
	p, _ = AllocateAnalyst(who, "en", 1, 2)
	second := first
	second.CaseID, second.Mode, second.Order, second.Choice.Risk = p.CaseID, p.Mode, 2, "high"
	result, err = ScoreAnalysts([]AnalystResult{first, second})
	if err != nil || result.CompletePairs["en"] != 1 || result.Groups[0].Misjudgments.Numerator != 0 || result.Groups[1].Misjudgments.Numerator != 1 {
		t.Fatalf("paired report %+v %v", result, err)
	}
	first.Source = "synthetic"
	result, err = ScoreAnalysts([]AnalystResult{first, second})
	if err != nil || result.CompletePairs["en"] != 0 || result.Incomplete != 1 || result.Synthetic != 1 {
		t.Fatalf("scripted and incomplete pairs entered analysis %+v %v", result, err)
	}
}
