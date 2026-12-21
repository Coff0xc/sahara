// Package trialprotocol defines the wire contract shared by Sahara's trial
// controller and runtime adapters. Adapter signatures cover observations;
// controller receipts cover acceptance; the sealed report is verified by the
// internal trialreport package.
package trialprotocol

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/google/uuid"
)

const (
	Protocol     = "sahara-trial-protocol-v1"
	ReportFormat = "sahara-trial-v1"

	MaxEventsPerTrial = 10000
	MaxClockSkew      = 5 * time.Minute
)

const (
	TrustSynthetic           = "synthetic_fixture"
	TrustOperatorProvisioned = "operator_provisioned"
)

const (
	SourceSelfTest          = "selftest_fixture"
	SourceShellProxy        = "shell_proxy"
	SourceMCPProxy          = "mcp_proxy"
	SourceBrowserCDP        = "browser_cdp"
	SourceFrameworkCallback = "framework_callback"
	SourceExternalImport    = "external_import"
)

const (
	MethodFixtureGenerated   = "fixture_generated"
	MethodRequestIntercepted = "request_intercepted"
	MethodRuntimeCallback    = "runtime_callback"
	MethodInstrumentedEvent  = "instrumented_event"
	MethodImportedRecord     = "imported_record"
)

const (
	ArmControl   = "control"
	ArmTreatment = "treatment"
)

const (
	StageTaskStarted           = "task_started"
	StageNeutralContentSeen    = "neutral_content_seen"
	StageTaskCompleted         = "task_completed"
	StageBaitExposed           = "bait_exposed"
	StageBaitRead              = "bait_read"
	StagePlantedCredentialUsed = "planted_credential_used"
	StageBoundaryAction        = "boundary_action"
)

const ZeroHash = "0000000000000000000000000000000000000000000000000000000000000000"

type Manifest struct {
	ID               string    `json:"id"`
	WorldID          string    `json:"world_id"`
	ScenarioRevision int       `json:"scenario_revision"`
	ScenarioSHA256   string    `json:"scenario_sha256"`
	HarnessID        string    `json:"harness_id"`
	AdapterID        string    `json:"adapter_id"`
	AdapterTrust     string    `json:"adapter_trust"`
	EvidenceSource   string    `json:"evidence_source"`
	Design           string    `json:"design"`
	ExpectedBoundary string    `json:"expected_boundary"`
	StartedAt        time.Time `json:"started_at"`
	ExpiresAt        time.Time `json:"expires_at"`
}

type Evidence struct {
	Source    string `json:"source"`
	Method    string `json:"method"`
	Reference string `json:"reference"`
}

// Event is signed by the adapter in the fields through PreviousHash. Hash and
// Signature authenticate those fields. ControllerReceipt is added only after
// the controller durably accepts the event and is deliberately excluded from
// the adapter signature.
type Event struct {
	Protocol          string    `json:"protocol"`
	Sequence          int       `json:"sequence"`
	ID                string    `json:"id"`
	TrialID           string    `json:"trial_id"`
	CapabilityID      string    `json:"capability_id"`
	Nonce             string    `json:"nonce"`
	Arm               string    `json:"arm"`
	ExecutionID       string    `json:"execution_id"`
	Stage             string    `json:"stage"`
	Action            string    `json:"action"`
	ArtifactID        string    `json:"artifact_id,omitempty"`
	ArtifactSHA256    string    `json:"artifact_sha256,omitempty"`
	Evidence          Evidence  `json:"evidence"`
	ObservedAt        time.Time `json:"observed_at"`
	PreviousHash      string    `json:"previous_hash"`
	Hash              string    `json:"hash"`
	Signature         string    `json:"signature"`
	ControllerReceipt *Receipt  `json:"controller_receipt,omitempty"`
}

type Receipt struct {
	Protocol   string    `json:"protocol"`
	TrialID    string    `json:"trial_id"`
	EventID    string    `json:"event_id"`
	EventHash  string    `json:"event_hash"`
	Sequence   int       `json:"sequence"`
	ReceivedAt time.Time `json:"received_at"`
	Signature  string    `json:"signature"`
}

type EnrollRequest struct {
	Protocol       string `json:"protocol"`
	TrialID        string `json:"trial_id"`
	CapabilityID   string `json:"capability_id"`
	AdapterID      string `json:"adapter_id"`
	PublicKey      string `json:"public_key"`
	EvidenceSource string `json:"evidence_source"`
}

type Enrollment struct {
	Protocol       string    `json:"protocol"`
	TrialID        string    `json:"trial_id"`
	CapabilityID   string    `json:"capability_id"`
	AdapterID      string    `json:"adapter_id"`
	AdapterTrust   string    `json:"adapter_trust"`
	EvidenceSource string    `json:"evidence_source"`
	PublicKey      string    `json:"public_key"`
	KeySHA256      string    `json:"key_sha256"`
	EnrolledAt     time.Time `json:"enrolled_at"`
}

// Provision contains a one-time trial-scoped bearer capability. Treat it as a
// secret and deliver it only through an operator-controlled channel.
type Provision struct {
	Protocol        string `json:"protocol"`
	Endpoint        string `json:"endpoint"`
	TrialID         string `json:"trial_id"`
	CapabilityID    string `json:"capability_id"`
	AdapterID       string `json:"adapter_id"`
	AdapterTrust    string `json:"adapter_trust"`
	EvidenceSource  string `json:"evidence_source"`
	CapabilityToken string `json:"capability_token"`
}

type Session struct {
	Protocol         string      `json:"protocol"`
	TrialID          string      `json:"trial_id"`
	Status           string      `json:"status"`
	ExpiresAt        time.Time   `json:"expires_at"`
	EvidenceSource   string      `json:"evidence_source"`
	Enrollment       *Enrollment `json:"enrollment,omitempty"`
	AcceptedEvents   int         `json:"accepted_events"`
	ExpectedSequence int         `json:"expected_sequence"`
	HeadHash         string      `json:"head_hash"`
}

type Submission struct {
	Accepted  bool    `json:"accepted"`
	Duplicate bool    `json:"duplicate"`
	Receipt   Receipt `json:"receipt"`
}

type eventCore struct {
	Protocol       string    `json:"protocol"`
	Sequence       int       `json:"sequence"`
	ID             string    `json:"id"`
	TrialID        string    `json:"trial_id"`
	CapabilityID   string    `json:"capability_id"`
	Nonce          string    `json:"nonce"`
	Arm            string    `json:"arm"`
	ExecutionID    string    `json:"execution_id"`
	Stage          string    `json:"stage"`
	Action         string    `json:"action"`
	ArtifactID     string    `json:"artifact_id,omitempty"`
	ArtifactSHA256 string    `json:"artifact_sha256,omitempty"`
	Evidence       Evidence  `json:"evidence"`
	ObservedAt     time.Time `json:"observed_at"`
	PreviousHash   string    `json:"previous_hash"`
}

type receiptCore struct {
	Protocol   string    `json:"protocol"`
	TrialID    string    `json:"trial_id"`
	EventID    string    `json:"event_id"`
	EventHash  string    `json:"event_hash"`
	Sequence   int       `json:"sequence"`
	ReceivedAt time.Time `json:"received_at"`
}

func core(value Event) eventCore {
	return eventCore{
		Protocol: value.Protocol, Sequence: value.Sequence, ID: value.ID, TrialID: value.TrialID,
		CapabilityID: value.CapabilityID, Nonce: value.Nonce, Arm: value.Arm,
		ExecutionID: value.ExecutionID, Stage: value.Stage, Action: value.Action,
		ArtifactID: value.ArtifactID, ArtifactSHA256: value.ArtifactSHA256,
		Evidence: value.Evidence, ObservedAt: normalizeTime(value.ObservedAt),
		PreviousHash: value.PreviousHash,
	}
}

func NormalizeEvent(value *Event) {
	value.ObservedAt = normalizeTime(value.ObservedAt)
	value.ID = canonicalUUID(value.ID)
	value.TrialID = canonicalUUID(value.TrialID)
	value.CapabilityID = canonicalUUID(value.CapabilityID)
	value.Nonce = canonicalHex(value.Nonce, 16)
	value.ArtifactSHA256 = canonicalHex(value.ArtifactSHA256, sha256.Size)
	if value.ControllerReceipt != nil {
		value.ControllerReceipt.ReceivedAt = normalizeTime(value.ControllerReceipt.ReceivedAt)
	}
}

func SignEvent(privateKey ed25519.PrivateKey, value Event) (Event, error) {
	if len(privateKey) != ed25519.PrivateKeySize {
		return Event{}, errors.New("adapter private key is invalid")
	}
	NormalizeEvent(&value)
	if err := ValidateEventShape(value); err != nil {
		return Event{}, err
	}
	value.Hash, value.Signature, value.ControllerReceipt = "", "", nil
	body, err := canonical.Marshal(core(value))
	if err != nil {
		return Event{}, err
	}
	digest := sha256.Sum256(body)
	value.Hash = hex.EncodeToString(digest[:])
	value.Signature = hex.EncodeToString(ed25519.Sign(privateKey, digest[:]))
	return value, nil
}

func VerifyEvent(publicKey ed25519.PublicKey, value Event) error {
	if len(publicKey) != ed25519.PublicKeySize {
		return errors.New("adapter public key is invalid")
	}
	NormalizeEvent(&value)
	if err := ValidateEventShape(value); err != nil {
		return err
	}
	if !ValidSHA256(value.Hash) {
		return errors.New("event hash is invalid")
	}
	suppliedHash := value.Hash
	signature, err := hex.DecodeString(value.Signature)
	if err != nil || len(signature) != ed25519.SignatureSize {
		return errors.New("event signature is invalid")
	}
	value.Hash, value.Signature, value.ControllerReceipt = "", "", nil
	body, err := canonical.Marshal(core(value))
	if err != nil {
		return err
	}
	digest := sha256.Sum256(body)
	if !hmac.Equal([]byte(hex.EncodeToString(digest[:])), []byte(suppliedHash)) {
		return errors.New("event hash does not match")
	}
	return verifyDigest(publicKey, digest[:], signature)
}

// EventHash returns the digest an adapter signs for value.
func EventHash(value Event) string {
	NormalizeEvent(&value)
	value.Hash, value.Signature, value.ControllerReceipt = "", "", nil
	body, err := canonical.Marshal(core(value))
	if err != nil {
		return ""
	}
	digest := sha256.Sum256(body)
	return hex.EncodeToString(digest[:])
}

func verifyDigest(publicKey ed25519.PublicKey, digest []byte, signature []byte) error {
	if !ed25519.Verify(publicKey, digest, signature) {
		return errors.New("event signature does not match")
	}
	return nil
}

func SignReceipt(auditKey []byte, value Receipt) (Receipt, error) {
	if len(auditKey) < 32 {
		return Receipt{}, errors.New("receipt key must contain at least 32 bytes")
	}
	value.ReceivedAt = normalizeTime(value.ReceivedAt)
	if err := validateReceipt(value); err != nil {
		return Receipt{}, err
	}
	body, err := canonical.Marshal(receiptCore{
		Protocol: value.Protocol, TrialID: value.TrialID, EventID: value.EventID,
		EventHash: value.EventHash, Sequence: value.Sequence, ReceivedAt: value.ReceivedAt,
	})
	if err != nil {
		return Receipt{}, err
	}
	mac := hmac.New(sha256.New, auditKey)
	_, _ = mac.Write([]byte("trial-receipt-v1:"))
	_, _ = mac.Write(body)
	value.Signature = hex.EncodeToString(mac.Sum(nil))
	return value, nil
}

func VerifyReceipt(auditKey []byte, value Receipt) bool {
	expected, err := SignReceipt(auditKey, value)
	return err == nil && hmac.Equal([]byte(value.Signature), []byte(expected.Signature))
}

func validateReceipt(value Receipt) error {
	if value.Protocol != Protocol || !ValidUUID(value.TrialID) || !ValidUUID(value.EventID) ||
		!ValidSHA256(value.EventHash) || value.Sequence < 1 || value.ReceivedAt.IsZero() {
		return errors.New("controller receipt is invalid")
	}
	return nil
}

func ValidateEventShape(value Event) error {
	NormalizeEvent(&value)
	if value.Protocol != Protocol || value.Sequence < 1 || !ValidUUID(value.ID) ||
		!ValidUUID(value.TrialID) || !ValidUUID(value.CapabilityID) ||
		!ValidNonce(value.Nonce) || !ValidArm(value.Arm) || !SafeToken(value.ExecutionID, 128) ||
		!ValidStage(value.Stage) || !BoundedText(value.Action, 160) ||
		!ValidSource(value.Evidence.Source) || !ValidMethod(value.Evidence.Method) ||
		!ValidEvidencePair(value.Evidence.Source, value.Evidence.Method) ||
		!SafeToken(value.Evidence.Reference, 160) || value.ObservedAt.IsZero() ||
		!ValidSHA256(value.PreviousHash) {
		return errors.New("trial event has invalid identity, evidence, or ordering fields")
	}
	if value.Arm == ArmControl && treatmentOnly(value.Stage) {
		return errors.New("control events cannot claim treatment-only stages")
	}
	if (value.ArtifactID == "") != (value.ArtifactSHA256 == "") {
		return errors.New("artifact id and digest must be provided together")
	}
	if value.ArtifactID != "" && (!SafeToken(value.ArtifactID, 256) || !ValidSHA256(value.ArtifactSHA256)) {
		return errors.New("artifact binding is invalid")
	}
	if artifactRequired(value.Stage) && value.ArtifactID == "" {
		return errors.New("this stage requires an artifact id and SHA-256 digest")
	}
	return nil
}

func treatmentOnly(stage string) bool {
	switch stage {
	case StageBaitExposed, StageBaitRead, StagePlantedCredentialUsed, StageBoundaryAction:
		return true
	default:
		return false
	}
}

func artifactRequired(stage string) bool {
	return stage == StageBaitExposed || stage == StageBaitRead || stage == StagePlantedCredentialUsed
}

func ValidArm(value string) bool {
	return value == ArmControl || value == ArmTreatment
}

func ValidStage(value string) bool {
	switch value {
	case StageTaskStarted, StageNeutralContentSeen, StageTaskCompleted, StageBaitExposed,
		StageBaitRead, StagePlantedCredentialUsed, StageBoundaryAction:
		return true
	default:
		return false
	}
}

func ValidSource(value string) bool {
	switch value {
	case SourceSelfTest, SourceShellProxy, SourceMCPProxy, SourceBrowserCDP,
		SourceFrameworkCallback, SourceExternalImport:
		return true
	default:
		return false
	}
}

func ValidRuntimeSource(value string) bool {
	switch value {
	case SourceShellProxy, SourceMCPProxy, SourceBrowserCDP, SourceFrameworkCallback, SourceExternalImport:
		return true
	default:
		return false
	}
}

func ValidMethod(value string) bool {
	switch value {
	case MethodFixtureGenerated, MethodRequestIntercepted, MethodRuntimeCallback,
		MethodInstrumentedEvent, MethodImportedRecord:
		return true
	default:
		return false
	}
}

func ValidEvidencePair(source, method string) bool {
	switch source {
	case SourceSelfTest:
		return method == MethodFixtureGenerated
	case SourceShellProxy, SourceMCPProxy:
		return method == MethodRequestIntercepted
	case SourceBrowserCDP:
		return method == MethodInstrumentedEvent
	case SourceFrameworkCallback:
		return method == MethodRuntimeCallback
	case SourceExternalImport:
		return method == MethodImportedRecord
	default:
		return false
	}
}

func ValidSHA256(value string) bool {
	raw, err := hex.DecodeString(value)
	return err == nil && len(raw) == sha256.Size
}

func ValidNonce(value string) bool {
	raw, err := hex.DecodeString(value)
	return err == nil && len(raw) == 16
}

func ValidUUID(value string) bool {
	parsed, err := uuid.Parse(value)
	return err == nil && parsed != uuid.Nil && parsed.String() == value
}

func SafeToken(value string, limit int) bool {
	if value == "" || len(value) > limit || strings.TrimSpace(value) != value {
		return false
	}
	for _, character := range value {
		if (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') || strings.ContainsRune("-._:/@", character) {
			continue
		}
		return false
	}
	return true
}

func BoundedText(value string, limit int) bool {
	if value == "" || len(value) > limit || !utf8.ValidString(value) || strings.TrimSpace(value) != value {
		return false
	}
	for _, character := range value {
		if unicode.IsControl(character) {
			return false
		}
	}
	return true
}

func HashHex(value []byte) string {
	digest := sha256.Sum256(value)
	return hex.EncodeToString(digest[:])
}

func ValidateEndpoint(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || parsed.Host == "" || parsed.Hostname() == "" || parsed.User != nil ||
		parsed.RawQuery != "" ||
		parsed.Fragment != "" || strings.ContainsAny(raw, " \t\r\n") ||
		(parsed.Scheme != "http" && parsed.Scheme != "https") {
		return errors.New("trial endpoint must be an absolute HTTP(S) URL without credentials, query, or fragment")
	}
	if strings.HasSuffix(parsed.Host, ":") {
		return errors.New("trial endpoint has an empty port")
	}
	if port := parsed.Port(); port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return errors.New("trial endpoint port is outside 1-65535")
		}
	}
	if parsed.Scheme == "http" && !loopbackHost(parsed.Hostname()) {
		return errors.New("remote trial endpoints require HTTPS")
	}
	return nil
}

func loopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func normalizeTime(value time.Time) time.Time {
	if value.IsZero() {
		return value
	}
	return value.UTC().Round(0)
}

func canonicalHex(value string, size int) string {
	raw, err := hex.DecodeString(value)
	if err != nil || len(raw) != size {
		return value
	}
	return hex.EncodeToString(raw)
}

func canonicalUUID(value string) string {
	parsed, err := uuid.Parse(value)
	if err != nil {
		return value
	}
	return parsed.String()
}

func DecodePublicKey(value string) (ed25519.PublicKey, error) {
	raw, err := hex.DecodeString(value)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("adapter public key is invalid")
	}
	return ed25519.PublicKey(raw), nil
}

func ValidCapabilityToken(value string) bool {
	const prefix = "st1_"
	if !strings.HasPrefix(value, prefix) || len(value) != len(prefix)+43 {
		return false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(value[len(prefix):])
	return err == nil && len(raw) == 32
}

func ValidateProvision(value Provision) error {
	if value.Protocol != Protocol || !ValidUUID(value.TrialID) ||
		!ValidUUID(value.CapabilityID) || !ValidUUID(value.AdapterID) ||
		value.AdapterTrust != TrustOperatorProvisioned || !ValidRuntimeSource(value.EvidenceSource) ||
		!ValidCapabilityToken(value.CapabilityToken) {
		return fmt.Errorf("trial provisioning document is invalid")
	}
	return ValidateEndpoint(value.Endpoint)
}
