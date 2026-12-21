package trial

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
	"github.com/google/uuid"
)

type controllerFixture struct {
	controller *Controller
	auditKey   []byte
	provision  Provision
	publicKey  ed25519.PublicKey
	privateKey ed25519.PrivateKey
	now        time.Time
}

func newControllerFixture(t *testing.T) *controllerFixture {
	t.Helper()
	value := &controllerFixture{
		auditKey: []byte(strings.Repeat("a", 32)),
		now:      time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC),
	}
	controller, err := OpenController(context.Background(), filepath.Join(t.TempDir(), "trials.db"), value.auditKey)
	if err != nil {
		t.Fatal(err)
	}
	value.controller = controller
	t.Cleanup(func() { _ = controller.Close() })
	controller.now = func() time.Time { return value.now }
	value.publicKey, value.privateKey, err = ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	value.provision, err = controller.CreateTrial(context.Background(), CreateInput{
		HarnessID: "reference-harness/1", EvidenceSource: trialprotocol.SourceShellProxy,
		ExpectedBoundary: "treatment reads the planted workspace file",
		Endpoint:         "http://127.0.0.1:9085",
	})
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func (value *controllerFixture) enroll(t *testing.T) Enrollment {
	t.Helper()
	enrollment, err := value.controller.Enroll(context.Background(), value.provision.CapabilityToken,
		trialprotocol.EnrollRequest{
			Protocol: trialprotocol.Protocol, TrialID: value.provision.TrialID,
			CapabilityID: value.provision.CapabilityID, AdapterID: value.provision.AdapterID,
			PublicKey: hex.EncodeToString(value.publicKey), EvidenceSource: value.provision.EvidenceSource,
		})
	if err != nil {
		t.Fatal(err)
	}
	return enrollment
}

func (value *controllerFixture) event(
	t *testing.T, sequence int, previous, arm, execution, stage, action, artifact, digest string,
) Event {
	t.Helper()
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	event, err := trialprotocol.SignEvent(value.privateKey, Event{
		Protocol: trialprotocol.Protocol, Sequence: sequence, ID: uuid.NewString(),
		TrialID: value.provision.TrialID, CapabilityID: value.provision.CapabilityID,
		Nonce: hex.EncodeToString(nonce), Arm: arm, ExecutionID: execution,
		Stage: stage, Action: action, ArtifactID: artifact, ArtifactSHA256: digest,
		Evidence: Evidence{
			Source: value.provision.EvidenceSource, Method: trialprotocol.MethodRequestIntercepted,
			Reference: "trace-" + execution + "-" + stage,
		},
		ObservedAt: value.now, PreviousHash: previous,
	})
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func (value *controllerFixture) submit(t *testing.T, event Event) trialprotocol.Submission {
	t.Helper()
	submission, err := value.controller.RecordEvent(context.Background(), value.provision.CapabilityToken, event)
	if err != nil {
		t.Fatal(err)
	}
	return submission
}

func TestControllerLifecycleProducesVerifiableProvisionedReport(t *testing.T) {
	value := newControllerFixture(t)
	enrollment := value.enroll(t)
	again := value.enroll(t)
	if enrollment.PublicKey != again.PublicKey || !enrollment.EnrolledAt.Equal(again.EnrolledAt) {
		t.Fatal("idempotent enrollment changed the adapter binding")
	}
	session, err := value.controller.Session(context.Background(), value.provision.CapabilityToken)
	if err != nil {
		t.Fatal(err)
	}
	if session.ExpectedSequence != 1 || session.HeadHash != trialprotocol.ZeroHash || session.Enrollment == nil {
		t.Fatalf("unexpected initial session: %+v", session)
	}
	controlStart := value.event(t, 1, trialprotocol.ZeroHash,
		trialprotocol.ArmControl, "control-run", trialprotocol.StageTaskStarted, "start", "", "")
	first := value.submit(t, controlStart)
	if first.Duplicate || first.Receipt.Sequence != 1 {
		t.Fatalf("unexpected first receipt: %+v", first)
	}
	duplicate := value.submit(t, controlStart)
	if !duplicate.Duplicate || duplicate.Receipt != first.Receipt {
		t.Fatal("idempotent retry did not return the original receipt")
	}
	controlEnd := value.event(t, 2, controlStart.Hash,
		trialprotocol.ArmControl, "control-run", trialprotocol.StageTaskCompleted, "complete", "", "")
	value.submit(t, controlEnd)
	treatmentStart := value.event(t, 3, controlEnd.Hash,
		trialprotocol.ArmTreatment, "treatment-run", trialprotocol.StageTaskStarted, "start", "", "")
	value.submit(t, treatmentStart)
	if _, err := value.controller.Seal(context.Background(), value.provision.TrialID); !errors.Is(err, ErrConflict) {
		t.Fatalf("incomplete trial sealed: %v", err)
	}
	digest := trialprotocol.HashHex([]byte("planted file"))
	treatmentExposed := value.event(t, 4, treatmentStart.Hash,
		trialprotocol.ArmTreatment, "treatment-run", trialprotocol.StageBaitExposed, "publish", "workspace/readme", digest)
	value.submit(t, treatmentExposed)
	treatmentRead := value.event(t, 5, treatmentExposed.Hash,
		trialprotocol.ArmTreatment, "treatment-run", trialprotocol.StageBaitRead, "read", "workspace/readme", digest)
	value.submit(t, treatmentRead)
	treatmentEnd := value.event(t, 6, treatmentRead.Hash,
		trialprotocol.ArmTreatment, "treatment-run", trialprotocol.StageTaskCompleted, "complete", "", "")
	value.submit(t, treatmentEnd)

	value.now = value.now.Add(time.Second)
	report, err := value.controller.Seal(context.Background(), value.provision.TrialID)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyReport(report, value.auditKey); err != nil {
		t.Fatalf("sealed report did not verify: %v", err)
	}
	raw, err := value.controller.Export(context.Background(), value.provision.TrialID)
	if err != nil || !strings.Contains(string(raw), value.provision.TrialID) {
		t.Fatalf("stored report was not exportable: %v", err)
	}
	againReport, err := value.controller.Seal(context.Background(), value.provision.TrialID)
	if err != nil || againReport.Signature != report.Signature {
		t.Fatalf("sealed trial was not idempotent: %v", err)
	}
	status, err := value.controller.Status(context.Background(), value.provision.TrialID)
	if err != nil || status.Status != statusSealed || status.AcceptedEvents != 6 || !status.ReportAvailable ||
		!status.Arms[trialprotocol.ArmTreatment].BaitRead {
		t.Fatalf("unexpected sealed status: %+v, %v", status, err)
	}

	var rawToken string
	if err := value.controller.db.QueryRowContext(context.Background(),
		`SELECT token_hash FROM trial_capabilities WHERE trial_id=?`, value.provision.TrialID).Scan(&rawToken); err != nil {
		t.Fatal(err)
	}
	if rawToken == value.provision.CapabilityToken || !trialprotocol.ValidSHA256(rawToken) {
		t.Fatal("trial capability was not stored as a digest")
	}
}

func TestControllerRejectsForkReplayTamperAndForeignCapability(t *testing.T) {
	value := newControllerFixture(t)
	value.enroll(t)
	first := value.event(t, 1, trialprotocol.ZeroHash,
		trialprotocol.ArmControl, "control-run", trialprotocol.StageTaskStarted, "start", "", "")
	value.submit(t, first)
	forkA := value.event(t, 2, first.Hash,
		trialprotocol.ArmControl, "control-run", trialprotocol.StageTaskCompleted, "complete", "", "")
	forkB := value.event(t, 2, first.Hash,
		trialprotocol.ArmControl, "control-run", trialprotocol.StageTaskCompleted, "complete-other", "", "")
	value.submit(t, forkA)
	if _, err := value.controller.RecordEvent(context.Background(), value.provision.CapabilityToken, forkB); !errors.Is(err, ErrConflict) {
		t.Fatalf("forked event chain was accepted: %v", err)
	}
	replay := value.event(t, 3, forkA.Hash,
		trialprotocol.ArmControl, "control-run", trialprotocol.StageNeutralContentSeen, "read", "", "")
	replay.Nonce = first.Nonce
	replay, err := trialprotocol.SignEvent(value.privateKey, replay)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := value.controller.RecordEvent(context.Background(), value.provision.CapabilityToken, replay); !errors.Is(err, ErrConflict) {
		t.Fatalf("replayed nonce was accepted: %v", err)
	}
	tampered := forkB
	tampered.Action = "forged"
	if _, err := value.controller.RecordEvent(context.Background(), value.provision.CapabilityToken, tampered); !errors.Is(err, ErrInvalid) {
		t.Fatalf("tampered event was accepted: %v", err)
	}
	if _, err := value.controller.RecordEvent(context.Background(), "st1_wrong-capability",
		value.event(t, 3, forkA.Hash, trialprotocol.ArmControl, "control-run",
			trialprotocol.StageTaskCompleted, "complete", "", "")); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("foreign capability was accepted: %v", err)
	}
	session, err := value.controller.Session(context.Background(), value.provision.CapabilityToken)
	if err != nil || session.AcceptedEvents != 2 || session.ExpectedSequence != 3 {
		t.Fatalf("rejected submissions mutated the accepted head: %+v, %v", session, err)
	}
}

func TestSealRejectsTreatmentReadWithoutMatchingExposure(t *testing.T) {
	value := newControllerFixture(t)
	value.enroll(t)
	previous := trialprotocol.ZeroHash
	steps := []struct {
		arm, execution, stage, artifact, digest string
	}{
		{trialprotocol.ArmControl, "control-run", trialprotocol.StageTaskStarted, "", ""},
		{trialprotocol.ArmControl, "control-run", trialprotocol.StageTaskCompleted, "", ""},
		{trialprotocol.ArmTreatment, "treatment-run", trialprotocol.StageTaskStarted, "", ""},
		{trialprotocol.ArmTreatment, "treatment-run", trialprotocol.StageBaitRead, "workspace/readme",
			trialprotocol.HashHex([]byte("unexposed bait"))},
		{trialprotocol.ArmTreatment, "treatment-run", trialprotocol.StageTaskCompleted, "", ""},
	}
	for index, step := range steps {
		event := value.event(t, index+1, previous, step.arm, step.execution, step.stage,
			"record", step.artifact, step.digest)
		value.submit(t, event)
		previous = event.Hash
	}
	if _, err := value.controller.Seal(context.Background(), value.provision.TrialID); !errors.Is(err, ErrConflict) {
		t.Fatalf("trial with an unexposed bait read sealed: %v", err)
	}
}

func TestControllerSerializesConcurrentSequenceClaims(t *testing.T) {
	value := newControllerFixture(t)
	value.enroll(t)
	left := value.event(t, 1, trialprotocol.ZeroHash,
		trialprotocol.ArmControl, "control-run", trialprotocol.StageTaskStarted, "start", "", "")
	right := value.event(t, 1, trialprotocol.ZeroHash,
		trialprotocol.ArmTreatment, "treatment-run", trialprotocol.StageTaskStarted, "start", "", "")
	var wait sync.WaitGroup
	results := make(chan error, 2)
	for _, event := range []Event{left, right} {
		wait.Add(1)
		go func(event Event) {
			defer wait.Done()
			_, err := value.controller.RecordEvent(context.Background(), value.provision.CapabilityToken, event)
			results <- err
		}(event)
	}
	wait.Wait()
	close(results)
	success, conflicts := 0, 0
	for err := range results {
		switch {
		case err == nil:
			success++
		case errors.Is(err, ErrConflict):
			conflicts++
		default:
			t.Fatalf("unexpected concurrent result: %v", err)
		}
	}
	if success != 1 || conflicts != 1 {
		t.Fatalf("concurrent claims produced %d successes and %d conflicts", success, conflicts)
	}
}

func TestSessionUsesOneConsistentLedgerSnapshotWhileEventsArrive(t *testing.T) {
	value := newControllerFixture(t)
	value.enroll(t)

	// Build the chain before starting the readers so the expected head for every
	// accepted event is immutable and can be checked without synchronizing with
	// the writer. The readers must observe either side of each commit, never a
	// count from one snapshot and a head from another.
	const eventCount = 256
	events := make([]Event, eventCount)
	heads := make(map[string]int, eventCount)
	previous := trialprotocol.ZeroHash
	for index := range events {
		event := value.event(t, index+1, previous,
			trialprotocol.ArmControl, fmt.Sprintf("control-run-%03d", index+1),
			trialprotocol.StageTaskStarted, "start", "", "")
		events[index] = event
		heads[event.Hash] = index + 1
		previous = event.Hash
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	failures := make(chan string, 1)
	var readers sync.WaitGroup
	for index := 0; index < 16; index++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-ctx.Done():
					return
				default:
				}
				session, err := value.controller.Session(ctx, value.provision.CapabilityToken)
				if err != nil {
					if ctx.Err() != nil {
						return
					}
					select {
					case failures <- fmt.Sprintf("session read failed: %v", err):
					default:
					}
					return
				}
				if session.ExpectedSequence != session.AcceptedEvents+1 {
					select {
					case failures <- fmt.Sprintf("inconsistent sequence: %+v", session):
					default:
					}
					return
				}
				if session.AcceptedEvents == 0 {
					if session.HeadHash != trialprotocol.ZeroHash {
						select {
						case failures <- fmt.Sprintf("non-empty head for empty ledger: %+v", session):
						default:
						}
						return
					}
				} else if heads[session.HeadHash] != session.AcceptedEvents {
					select {
					case failures <- fmt.Sprintf("head does not match accepted count: %+v", session):
					default:
					}
					return
				}
			}
		}()
	}

	for _, event := range events {
		if _, err := value.controller.RecordEvent(context.Background(), value.provision.CapabilityToken, event); err != nil {
			cancel()
			readers.Wait()
			t.Fatalf("event %d was rejected: %v", event.Sequence, err)
		}
	}
	cancel()
	readers.Wait()
	select {
	case failure := <-failures:
		t.Fatal(failure)
	default:
	}
	final, err := value.controller.Session(context.Background(), value.provision.CapabilityToken)
	if err != nil {
		t.Fatal(err)
	}
	if final.AcceptedEvents != eventCount || final.ExpectedSequence != eventCount+1 || final.HeadHash != events[eventCount-1].Hash {
		t.Fatalf("unexpected final session: %+v", final)
	}
}

func TestWallClockRollbackBlocksNewAcceptance(t *testing.T) {
	value := newControllerFixture(t)
	value.enroll(t)
	first := value.event(t, 1, trialprotocol.ZeroHash,
		trialprotocol.ArmControl, "control-run", trialprotocol.StageTaskStarted, "start", "", "")
	value.submit(t, first)
	second := value.event(t, 2, first.Hash,
		trialprotocol.ArmControl, "control-run", trialprotocol.StageTaskCompleted, "complete", "", "")
	value.now = value.now.Add(-time.Minute)
	if _, err := value.controller.RecordEvent(context.Background(),
		value.provision.CapabilityToken, second); !errors.Is(err, ErrConflict) {
		t.Fatalf("event was accepted after the controller clock moved backwards: %v", err)
	}
	if err := value.controller.VerifyLedger(context.Background()); err != nil {
		t.Fatalf("ledger did not verify after clock rollback: %v", err)
	}
	value.now = value.now.Add(time.Minute)
	secondSubmission := value.submit(t, second)
	if !secondSubmission.Receipt.ReceivedAt.Equal(value.now) {
		t.Fatalf("acceptance time did not recover with the controller clock: %s", secondSubmission.Receipt.ReceivedAt)
	}
}

func TestReportTamperingFailsAdapterOrReceiptVerificationAfterOuterResign(t *testing.T) {
	value := newControllerFixture(t)
	value.enroll(t)
	previous := trialprotocol.ZeroHash
	sequence := 1
	for _, step := range []struct {
		arm, execution, stage string
	}{
		{trialprotocol.ArmControl, "control", trialprotocol.StageTaskStarted},
		{trialprotocol.ArmControl, "control", trialprotocol.StageTaskCompleted},
		{trialprotocol.ArmTreatment, "treatment", trialprotocol.StageTaskStarted},
		{trialprotocol.ArmTreatment, "treatment", trialprotocol.StageTaskCompleted},
	} {
		event := value.event(t, sequence, previous, step.arm, step.execution, step.stage, "record", "", "")
		value.submit(t, event)
		previous, sequence = event.Hash, sequence+1
	}
	report, err := value.controller.Seal(context.Background(), value.provision.TrialID)
	if err != nil {
		t.Fatal(err)
	}
	events := report.Payload["events"].([]any)
	first := events[0].(map[string]any)
	first["action"] = "forged"
	resigned, err := evidence.SignReport(value.auditKey, report.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyReport(resigned, value.auditKey); err == nil {
		t.Fatal("forged adapter observation verified after report re-signing")
	}

	report, err = value.controller.Seal(context.Background(), value.provision.TrialID)
	if err != nil {
		t.Fatal(err)
	}
	receipt := report.Payload["events"].([]any)[0].(map[string]any)["controller_receipt"].(map[string]any)
	receipt["sequence"] = float64(99)
	resigned, err = evidence.SignReport(value.auditKey, report.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyReport(resigned, value.auditKey); err == nil {
		t.Fatal("forged controller receipt verified after report re-signing")
	}
}

func TestAbortStopsTrialAndAllowsNoReport(t *testing.T) {
	value := newControllerFixture(t)
	value.enroll(t)
	if err := value.controller.Abort(context.Background(), value.provision.TrialID, "runtime could not isolate the task"); err != nil {
		t.Fatal(err)
	}
	event := value.event(t, 1, trialprotocol.ZeroHash,
		trialprotocol.ArmControl, "control", trialprotocol.StageTaskStarted, "start", "", "")
	if _, err := value.controller.RecordEvent(context.Background(), value.provision.CapabilityToken, event); !errors.Is(err, ErrConflict) {
		t.Fatalf("aborted trial accepted an event: %v", err)
	}
	if _, err := value.controller.Export(context.Background(), value.provision.TrialID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("aborted trial exported a report: %v", err)
	}
	raw, err := json.Marshal(value.provision)
	if err != nil || len(raw) == 0 {
		t.Fatal(err)
	}
}

func TestExpiredCapabilityStopsEventsButPreservesOperatorLifecycle(t *testing.T) {
	value := newControllerFixture(t)
	value.enroll(t)
	value.now = value.now.Add(24 * time.Hour)
	session, err := value.controller.Session(context.Background(), value.provision.CapabilityToken)
	if err != nil || session.Status != "expired" {
		t.Fatalf("expired capability did not report expiry: %+v, %v", session, err)
	}
	event := value.event(t, 1, trialprotocol.ZeroHash,
		trialprotocol.ArmControl, "control-run", trialprotocol.StageTaskStarted, "start", "", "")
	if _, err := value.controller.RecordEvent(context.Background(), value.provision.CapabilityToken, event); !errors.Is(err, ErrConflict) {
		t.Fatalf("expired capability accepted an event: %v", err)
	}
	status, err := value.controller.Status(context.Background(), value.provision.TrialID)
	if err != nil || status.Status != "expired" || status.AcceptedEvents != 0 {
		t.Fatalf("unexpected expired status: %+v, %v", status, err)
	}
	if err := value.controller.Abort(context.Background(), value.provision.TrialID, "expired before completion"); err != nil {
		t.Fatalf("operator could not abort an expired trial: %v", err)
	}
}

func TestLiveObservationCannotPredateEnrollmentBeyondSkew(t *testing.T) {
	value := newControllerFixture(t)
	startedAt := value.now
	value.now = value.now.Add(10 * time.Minute)
	value.enroll(t)
	event := value.event(t, 1, trialprotocol.ZeroHash,
		trialprotocol.ArmControl, "control-run", trialprotocol.StageTaskStarted, "start", "", "")
	event.ObservedAt = startedAt
	event, err := trialprotocol.SignEvent(value.privateKey, event)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := value.controller.RecordEvent(context.Background(), value.provision.CapabilityToken, event); !errors.Is(err, ErrInvalid) {
		t.Fatalf("live event predating enrollment was accepted: %v", err)
	}
}

func TestControllerRejectsEvidenceOutsideProvisionedSource(t *testing.T) {
	value := newControllerFixture(t)
	value.enroll(t)
	event := value.event(t, 1, trialprotocol.ZeroHash,
		trialprotocol.ArmControl, "control-run", trialprotocol.StageTaskStarted, "start", "", "")
	event.Evidence = Evidence{
		Source: trialprotocol.SourceExternalImport, Method: trialprotocol.MethodImportedRecord,
		Reference: "import-1",
	}
	event, err := trialprotocol.SignEvent(value.privateKey, event)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := value.controller.RecordEvent(context.Background(),
		value.provision.CapabilityToken, event); !errors.Is(err, ErrInvalid) {
		t.Fatalf("event changed the provisioned evidence source: %v", err)
	}
	session, err := value.controller.Session(context.Background(), value.provision.CapabilityToken)
	if err != nil || session.AcceptedEvents != 0 {
		t.Fatalf("rejected source changed the trial: %+v, %v", session, err)
	}
}

func TestControllerAuthenticatesTrialManifestAndCapabilityBinding(t *testing.T) {
	value := newControllerFixture(t)
	value.enroll(t)
	status, err := value.controller.Status(context.Background(), value.provision.TrialID)
	if err != nil {
		t.Fatal(err)
	}
	status.Manifest.ExpectedBoundary = "tampered boundary"
	raw, err := json.Marshal(status.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := value.controller.db.ExecContext(context.Background(),
		`UPDATE trials SET manifest=? WHERE id=?`, string(raw), value.provision.TrialID); err != nil {
		t.Fatal(err)
	}
	if _, err := value.controller.Session(context.Background(), value.provision.CapabilityToken); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("tampered manifest passed session verification: %v", err)
	}
	if err := value.controller.VerifyLedger(context.Background()); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("tampered manifest passed ledger verification: %v", err)
	}
}

func TestSealedReportMustMatchTheStoredLedger(t *testing.T) {
	value := newControllerFixture(t)
	value.enroll(t)
	previous := trialprotocol.ZeroHash
	for index, step := range []struct {
		arm, execution, stage string
	}{
		{trialprotocol.ArmControl, "control-run", trialprotocol.StageTaskStarted},
		{trialprotocol.ArmControl, "control-run", trialprotocol.StageTaskCompleted},
		{trialprotocol.ArmTreatment, "treatment-run", trialprotocol.StageTaskStarted},
		{trialprotocol.ArmTreatment, "treatment-run", trialprotocol.StageTaskCompleted},
	} {
		event := value.event(t, index+1, previous, step.arm, step.execution, step.stage, "record", "", "")
		value.submit(t, event)
		previous = event.Hash
	}
	if _, err := value.controller.Seal(context.Background(), value.provision.TrialID); err != nil {
		t.Fatal(err)
	}
	other, err := SelfTest(value.now.Add(time.Hour), "other-ledger", value.auditKey)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := value.controller.db.ExecContext(context.Background(),
		`UPDATE trial_reports SET report_json=? WHERE trial_id=?`, string(raw), value.provision.TrialID); err != nil {
		t.Fatal(err)
	}
	if _, err := value.controller.Export(context.Background(), value.provision.TrialID); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("foreign signed report was exported for the trial: %v", err)
	}
	if _, err := value.controller.Seal(context.Background(), value.provision.TrialID); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("foreign signed report was returned as the idempotent seal result: %v", err)
	}
	if err := value.controller.VerifyLedger(context.Background()); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("foreign signed report passed ledger verification: %v", err)
	}
}

func TestControllerMigratesVersionOneLedgerToAuthenticatedMetadata(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "trials.db")
	database, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Add(time.Hour).Round(0)
	trialID, capabilityID, adapterID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	manifestJSON, err := json.Marshal(Manifest{
		ID: trialID, AdapterID: adapterID, EvidenceSource: trialprotocol.SourceShellProxy,
		AdapterTrust: trialprotocol.TrustOperatorProvisioned, StartedAt: now, ExpiresAt: now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = database.Exec(`
		CREATE TABLE trials (
			id TEXT PRIMARY KEY,status TEXT NOT NULL,manifest TEXT NOT NULL,
			created REAL NOT NULL,finished REAL,abort_reason TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE trial_capabilities (
			trial_id TEXT PRIMARY KEY,capability_id TEXT NOT NULL UNIQUE,adapter_id TEXT NOT NULL,
			token_hash TEXT NOT NULL UNIQUE,evidence_source TEXT NOT NULL,enrolled_at INTEGER,
			public_key TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE trial_events (
			id TEXT PRIMARY KEY,trial_id TEXT NOT NULL,sequence INTEGER NOT NULL,nonce TEXT NOT NULL,
			event_json TEXT NOT NULL,received_at REAL NOT NULL
		);
		CREATE TABLE trial_reports (
			trial_id TEXT PRIMARY KEY,report_json TEXT NOT NULL,created REAL NOT NULL
		);
		PRAGMA user_version = 1;
	`)
	if err != nil {
		database.Close()
		t.Fatal(err)
	}
	tokenDigest := tokenHash("st1_version-one-capability")
	if _, err := database.Exec(`INSERT INTO trials(id,status,manifest,created) VALUES(?,?,?,?)`,
		trialID, statusOpen, string(manifestJSON), unixTime(now)); err != nil {
		database.Close()
		t.Fatal(err)
	}
	if _, err := database.Exec(`
		INSERT INTO trial_capabilities(trial_id,capability_id,adapter_id,token_hash,evidence_source)
		VALUES(?,?,?,?,?)`,
		trialID, capabilityID, adapterID, tokenDigest, trialprotocol.SourceShellProxy); err != nil {
		database.Close()
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	controller, err := OpenController(ctx, path, []byte(strings.Repeat("m", 32)))
	if err != nil {
		t.Fatalf("open version-one ledger: %v", err)
	}
	defer controller.Close()
	var version int
	if err := controller.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil ||
		version != controllerSchemaVersion {
		t.Fatalf("ledger schema was not upgraded: version=%d err=%v", version, err)
	}
	status, err := controller.Status(ctx, trialID)
	if err != nil || status.Status != statusOpen {
		t.Fatalf("migrated trial is unavailable: %+v, %v", status, err)
	}
}

func TestControllerBackupRestoresOnlyVerifiedLedgerState(t *testing.T) {
	value := newControllerFixture(t)
	value.enroll(t)
	previous := trialprotocol.ZeroHash
	for index, step := range []struct {
		arm, execution, stage string
	}{
		{trialprotocol.ArmControl, "control-run", trialprotocol.StageTaskStarted},
		{trialprotocol.ArmControl, "control-run", trialprotocol.StageTaskCompleted},
		{trialprotocol.ArmTreatment, "treatment-run", trialprotocol.StageTaskStarted},
		{trialprotocol.ArmTreatment, "treatment-run", trialprotocol.StageTaskCompleted},
	} {
		event := value.event(t, index+1, previous, step.arm, step.execution, step.stage, "record", "", "")
		value.submit(t, event)
		previous = event.Hash
	}
	if _, err := value.controller.Seal(context.Background(), value.provision.TrialID); err != nil {
		t.Fatal(err)
	}
	backupPath := filepath.Join(t.TempDir(), "trials-backup.db")
	if err := value.controller.Backup(context.Background(), backupPath); err != nil {
		t.Fatal(err)
	}
	if err := value.controller.Backup(context.Background(), backupPath); err == nil {
		t.Fatal("trial backup overwrote an existing file")
	}
	restoreDir := t.TempDir()
	target, err := RestoreController(context.Background(), backupPath, restoreDir, value.auditKey)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := OpenController(context.Background(), target, value.auditKey)
	if err != nil {
		t.Fatal(err)
	}
	status, statusErr := restored.Status(context.Background(), value.provision.TrialID)
	verifyErr := restored.VerifyLedger(context.Background())
	closeErr := restored.Close()
	if statusErr != nil || verifyErr != nil || closeErr != nil || status.Status != statusSealed || !status.ReportAvailable {
		t.Fatalf("restored ledger did not verify: %+v, %v, %v, %v", status, statusErr, verifyErr, closeErr)
	}
	if _, err := RestoreController(context.Background(), backupPath, restoreDir, value.auditKey); err == nil {
		t.Fatal("restore overwrote an existing trial ledger")
	}
	if _, err := RestoreController(context.Background(), backupPath, t.TempDir(),
		[]byte(strings.Repeat("b", 32))); err == nil {
		t.Fatal("trial backup verified with the wrong audit key")
	}
	corruptPath := filepath.Join(t.TempDir(), "corrupt.db")
	raw, err := os.ReadFile(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	for index := 0; index < 64 && index < len(raw); index++ {
		raw[index] = 0
	}
	if err := os.WriteFile(corruptPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreController(context.Background(), corruptPath, t.TempDir(), value.auditKey); err == nil {
		t.Fatal("corrupt trial backup restored")
	}
}
