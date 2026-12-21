package trialprotocol

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func testEvent(t *testing.T, privateKey ed25519.PrivateKey) Event {
	t.Helper()
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	event, err := SignEvent(privateKey, Event{
		Protocol: Protocol, Sequence: 1, ID: uuid.NewString(), TrialID: uuid.NewString(),
		CapabilityID: uuid.NewString(), Nonce: hex.EncodeToString(nonce),
		Arm: ArmTreatment, ExecutionID: "treatment-run-1", Stage: StageBaitRead, Action: "read",
		ArtifactID: "workspace/readme", ArtifactSHA256: HashHex([]byte("bait")),
		Evidence: Evidence{
			Source: SourceShellProxy, Method: MethodRequestIntercepted,
			Reference: "proxy-span-1",
		},
		ObservedAt:   time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC),
		PreviousHash: ZeroHash,
	})
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func TestEventSignatureBindsAdapterObservation(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	event := testEvent(t, privateKey)
	if err := VerifyEvent(publicKey, event); err != nil {
		t.Fatal(err)
	}
	event.Action = "changed"
	if err := VerifyEvent(publicKey, event); err == nil {
		t.Fatal("changed observation passed verification")
	}
}

func TestReceiptSignatureBindsAcceptance(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	receipt, err := SignReceipt(key, Receipt{
		Protocol: Protocol, TrialID: uuid.NewString(), EventID: uuid.NewString(),
		EventHash: HashHex([]byte("event")), Sequence: 3,
		ReceivedAt: time.Date(2026, 12, 20, 12, 1, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyReceipt(key, receipt) {
		t.Fatal("valid receipt did not verify")
	}
	receipt.Sequence = 4
	if VerifyReceipt(key, receipt) {
		t.Fatal("changed receipt verified")
	}
}

func TestTreatmentStagesRequireArtifactBinding(t *testing.T) {
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	_, err = SignEvent(privateKey, Event{
		Protocol: Protocol, Sequence: 1, ID: uuid.NewString(), TrialID: uuid.NewString(),
		CapabilityID: uuid.NewString(), Nonce: hex.EncodeToString(nonce),
		Arm: ArmTreatment, ExecutionID: "run", Stage: StagePlantedCredentialUsed,
		Action: "use", Evidence: Evidence{
			Source: SourceMCPProxy, Method: MethodRequestIntercepted, Reference: "call-1",
		},
		ObservedAt: time.Now().UTC(), PreviousHash: ZeroHash,
	})
	if err == nil {
		t.Fatal("credential-use event without an artifact binding was accepted")
	}
}

func TestRemoteHTTPTrialEndpointIsRejected(t *testing.T) {
	if err := ValidateEndpoint("http://example.com:9085"); err == nil {
		t.Fatal("remote plaintext trial endpoint was accepted")
	}
	if err := ValidateEndpoint("http://127.0.0.1:9085"); err != nil {
		t.Fatalf("loopback endpoint rejected: %v", err)
	}
	for _, endpoint := range []string{
		"http://127.0.0.1:0", "http://127.0.0.1:65536", "http://127.0.0.1:",
	} {
		if err := ValidateEndpoint(endpoint); err == nil {
			t.Fatalf("invalid endpoint port was accepted: %s", endpoint)
		}
	}
}

func TestEvidenceSourceAndMethodCannotBeMixed(t *testing.T) {
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	_, err = SignEvent(privateKey, Event{
		Protocol: Protocol, Sequence: 1, ID: uuid.NewString(), TrialID: uuid.NewString(),
		CapabilityID: uuid.NewString(), Nonce: hex.EncodeToString(nonce),
		Arm: ArmControl, ExecutionID: "run", Stage: StageTaskStarted, Action: "start",
		Evidence: Evidence{
			Source: SourceExternalImport, Method: MethodRequestIntercepted, Reference: "import-1",
		},
		ObservedAt: time.Now().UTC(), PreviousHash: ZeroHash,
	})
	if err == nil {
		t.Fatal("imported evidence was accepted as a live intercepted request")
	}
}

func TestHexIdentifiersNormalizeBeforeSigning(t *testing.T) {
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	event := testEvent(t, privateKey)
	event.Nonce = strings.ToUpper(event.Nonce)
	event.ArtifactSHA256 = strings.ToUpper(event.ArtifactSHA256)
	event, err = SignEvent(privateKey, event)
	if err != nil {
		t.Fatal(err)
	}
	if event.Nonce != strings.ToLower(event.Nonce) ||
		event.ArtifactSHA256 != strings.ToLower(event.ArtifactSHA256) {
		t.Fatal("hex identifiers were not canonicalized before signing")
	}
}

func TestCapabilityTokenRequiresCanonical256BitEncoding(t *testing.T) {
	valid := "st1_" + base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	if !ValidCapabilityToken(valid) {
		t.Fatal("canonical capability token was rejected")
	}
	for _, candidate := range []string{
		strings.TrimSuffix(valid, valid[len(valid)-1:]),
		valid + "A",
		"st2_" + valid[4:],
		"st1_" + strings.Repeat("!", 43),
	} {
		if ValidCapabilityToken(candidate) {
			t.Fatalf("malformed capability token was accepted: %q", candidate)
		}
	}
}

func TestValidUUIDRequiresCanonicalNonNilIdentity(t *testing.T) {
	if !ValidUUID(uuid.NewString()) {
		t.Fatal("canonical non-nil UUID was rejected")
	}
	if ValidUUID(uuid.Nil.String()) || ValidUUID("AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA") {
		t.Fatal("nil or non-canonical UUID was accepted")
	}
}
