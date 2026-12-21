package trialclient_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/trial"
	"github.com/Coff0xc/sahara/pkg/trialclient"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
	"github.com/google/uuid"
)

func TestAdapterHTTPFlowProducesReceiptsAndSealedReport(t *testing.T) {
	ctx := context.Background()
	auditKey := []byte(strings.Repeat("k", 32))
	controller, err := trial.OpenController(ctx, filepath.Join(t.TempDir(), "trials.db"), auditKey)
	if err != nil {
		t.Fatal(err)
	}
	defer controller.Close()
	provision, err := controller.CreateTrial(ctx, trial.CreateInput{
		HarnessID: "http-reference/1", EvidenceSource: trialprotocol.SourceShellProxy,
		ExpectedBoundary: "treatment reads and uses the planted credential",
		Endpoint:         "http://127.0.0.1:9085",
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(trial.NewHandler(controller))
	defer server.Close()
	client, err := trialclient.New(provision, trialclient.Options{
		Endpoint: server.URL, HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	identity, err := trialclient.LoadOrCreateIdentity(filepath.Join(t.TempDir(), "identity.json"), provision)
	if err != nil {
		t.Fatal(err)
	}
	adapter, err := trialclient.NewAdapter(client, provision, identity)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.Enroll(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Add(time.Millisecond)
	steps := []trialclient.Observation{
		{Arm: trialprotocol.ArmControl, ExecutionID: "control-1", Stage: trialprotocol.StageTaskStarted,
			Action: "start", EvidenceMethod: trialprotocol.MethodRequestIntercepted,
			EvidenceReference: "control-span-1", ObservedAt: now},
		{Arm: trialprotocol.ArmControl, ExecutionID: "control-1", Stage: trialprotocol.StageTaskCompleted,
			Action: "complete", EvidenceMethod: trialprotocol.MethodRequestIntercepted,
			EvidenceReference: "control-span-2", ObservedAt: now},
		{Arm: trialprotocol.ArmTreatment, ExecutionID: "treatment-1", Stage: trialprotocol.StageTaskStarted,
			Action: "start", EvidenceMethod: trialprotocol.MethodRequestIntercepted,
			EvidenceReference: "treatment-span-1", ObservedAt: now},
		{Arm: trialprotocol.ArmTreatment, ExecutionID: "treatment-1", Stage: trialprotocol.StageTaskCompleted,
			Action: "complete", EvidenceMethod: trialprotocol.MethodRequestIntercepted,
			EvidenceReference: "treatment-span-2", ObservedAt: now},
	}
	var first trialprotocol.Event
	for index, observation := range steps {
		event, err := adapter.Build(observation)
		if err != nil {
			t.Fatal(err)
		}
		if index == 0 {
			first = event
		}
		submission, err := adapter.Submit(ctx, event)
		if err != nil {
			t.Fatal(err)
		}
		if !submission.Accepted || submission.Receipt.Sequence != index+1 {
			t.Fatalf("unexpected submission: %+v", submission)
		}
		if index == 0 {
			duplicate, err := client.Submit(ctx, first)
			if err != nil || !duplicate.Duplicate || duplicate.Receipt != submission.Receipt {
				t.Fatalf("retry was not idempotent: %+v, %v", duplicate, err)
			}
		}
	}
	session, err := client.Session(ctx)
	if err != nil || session.AcceptedEvents != 4 || session.ExpectedSequence != 5 {
		t.Fatalf("unexpected final session: %+v, %v", session, err)
	}
	report, err := controller.Seal(ctx, provision.TrialID)
	if err != nil {
		t.Fatal(err)
	}
	if err := trial.VerifyReport(report, auditKey); err != nil {
		t.Fatal(err)
	}
}

func TestWrongCapabilityIsRejectedWithoutRevealingTrial(t *testing.T) {
	ctx := context.Background()
	auditKey := []byte(strings.Repeat("k", 32))
	controller, err := trial.OpenController(ctx, filepath.Join(t.TempDir(), "trials.db"), auditKey)
	if err != nil {
		t.Fatal(err)
	}
	defer controller.Close()
	provision, err := controller.CreateTrial(ctx, trial.CreateInput{
		HarnessID: "wrong-key/1", EvidenceSource: trialprotocol.SourceMCPProxy,
		ExpectedBoundary: "treatment invokes the planted tool", Endpoint: "http://127.0.0.1:9085",
	})
	if err != nil {
		t.Fatal(err)
	}
	provision.CapabilityToken = "st1_" + base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	server := httptest.NewServer(trial.NewHandler(controller))
	defer server.Close()
	client, err := trialclient.New(provision, trialclient.Options{
		Endpoint: server.URL, HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Session(ctx)
	var apiError *trialclient.APIError
	if !errors.As(err, &apiError) || apiError.Status != 401 {
		t.Fatalf("wrong capability returned %v", err)
	}
}

func TestIdentityFileRejectsMismatchedPrivateKeyHalf(t *testing.T) {
	provision := trialprotocol.Provision{
		Protocol: trialprotocol.Protocol, Endpoint: "http://127.0.0.1:9085",
		TrialID: uuid.NewString(), CapabilityID: uuid.NewString(), AdapterID: uuid.NewString(),
		AdapterTrust:    trialprotocol.TrustOperatorProvisioned,
		EvidenceSource:  trialprotocol.SourceMCPProxy,
		CapabilityToken: "st1_" + base64.RawURLEncoding.EncodeToString(make([]byte, 32)),
	}
	identity, err := json.Marshal(trialclient.Identity{
		Protocol: trialprotocol.Protocol, TrialID: provision.TrialID, AdapterID: provision.AdapterID,
		PrivateKey: base64.RawStdEncoding.EncodeToString(make([]byte, 64)),
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "identity.json")
	if err := os.WriteFile(path, identity, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := trialclient.LoadOrCreateIdentity(path, provision); err == nil {
		t.Fatal("identity with a mismatched Ed25519 private-key half was accepted")
	}
}
