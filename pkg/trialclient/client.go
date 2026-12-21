// Package trialclient implements the HTTP and signing side of Sahara's
// operator-provisioned trial protocol.
package trialclient

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
	"github.com/google/uuid"
)

const (
	maxResponseBytes = 256 << 10
	maxIdentityBytes = 16 << 10
	maxCAFileBytes   = 1 << 20
)

type Options struct {
	CAFile     string
	HTTPClient *http.Client
	Endpoint   string
}

// Client is a redirect-free HTTP client for one trial capability.
type Client struct {
	endpoint     string
	token        string
	trialID      string
	capabilityID string
	adapterID    string
	source       string
	http         *http.Client
}

type APIError struct {
	Status int
	Code   string
}

func (value *APIError) Error() string {
	if value.Code == "" {
		return fmt.Sprintf("trial controller returned HTTP %d", value.Status)
	}
	return fmt.Sprintf("trial controller returned HTTP %d (%s)", value.Status, value.Code)
}

type Observation struct {
	Arm               string
	ExecutionID       string
	Stage             string
	Action            string
	ArtifactID        string
	ArtifactSHA256    string
	EvidenceMethod    string
	EvidenceReference string
	ObservedAt        time.Time
}

type Identity struct {
	Protocol   string `json:"protocol"`
	TrialID    string `json:"trial_id"`
	AdapterID  string `json:"adapter_id"`
	PrivateKey string `json:"private_key"`
}

func New(provision trialprotocol.Provision, options Options) (*Client, error) {
	if err := trialprotocol.ValidateProvision(provision); err != nil {
		return nil, err
	}
	endpoint := provision.Endpoint
	if options.Endpoint != "" {
		endpoint = options.Endpoint
	}
	endpoint = strings.TrimRight(endpoint, "/")
	if err := trialprotocol.ValidateEndpoint(endpoint); err != nil {
		return nil, err
	}
	var httpClient *http.Client
	if options.HTTPClient != nil {
		if options.CAFile != "" {
			return nil, errors.New("choose either a custom HTTP client or CA file")
		}
		copied := *options.HTTPClient
		httpClient = &copied
	} else {
		transport, ok := http.DefaultTransport.(*http.Transport)
		if !ok {
			return nil, errors.New("default HTTP transport is unavailable")
		}
		cloned := transport.Clone()
		tlsConfig := cloned.TLSClientConfig
		if tlsConfig == nil {
			tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		} else {
			tlsConfig = tlsConfig.Clone()
			if tlsConfig.MinVersion < tls.VersionTLS12 {
				tlsConfig.MinVersion = tls.VersionTLS12
			}
		}
		if options.CAFile != "" {
			pool, err := rootPool(options.CAFile)
			if err != nil {
				return nil, err
			}
			tlsConfig.RootCAs = pool
		}
		cloned.TLSClientConfig = tlsConfig
		httpClient = &http.Client{Transport: cloned}
	}
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	if httpClient.Timeout == 0 {
		httpClient.Timeout = 20 * time.Second
	}
	return &Client{
		endpoint: endpoint, token: provision.CapabilityToken, trialID: provision.TrialID,
		capabilityID: provision.CapabilityID, adapterID: provision.AdapterID,
		source: provision.EvidenceSource, http: httpClient,
	}, nil
}

func rootPool(path string) (*x509.CertPool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read trial CA file: %w", err)
	}
	if len(raw) == 0 || len(raw) > maxCAFileBytes {
		return nil, errors.New("trial CA file is empty or too large")
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(raw) {
		return nil, errors.New("trial CA file contains no usable certificate")
	}
	return pool, nil
}

func (value *Client) Enroll(ctx context.Context, publicKey ed25519.PublicKey) (trialprotocol.Enrollment, error) {
	if len(publicKey) != ed25519.PublicKeySize {
		return trialprotocol.Enrollment{}, errors.New("adapter public key is invalid")
	}
	// The capability token, not the caller, determines trial and source. The
	// enrollment request repeats the provisioned identifiers so the controller
	// can reject a mismatched provisioning document.
	var response trialprotocol.Enrollment
	request := trialprotocol.EnrollRequest{
		Protocol: trialprotocol.Protocol, TrialID: value.provisionIdentity().TrialID,
		CapabilityID:   value.provisionIdentity().CapabilityID,
		AdapterID:      value.provisionIdentity().AdapterID,
		PublicKey:      hex.EncodeToString(publicKey),
		EvidenceSource: value.provisionIdentity().EvidenceSource,
	}
	if err := value.do(ctx, http.MethodPost, "/v1/enroll", request, &response); err != nil {
		return trialprotocol.Enrollment{}, err
	}
	if response.TrialID != request.TrialID || response.CapabilityID != request.CapabilityID ||
		response.Protocol != trialprotocol.Protocol || response.AdapterID != request.AdapterID ||
		response.AdapterTrust != trialprotocol.TrustOperatorProvisioned ||
		response.EvidenceSource != request.EvidenceSource || response.PublicKey != request.PublicKey ||
		response.EnrolledAt.IsZero() {
		return trialprotocol.Enrollment{}, errors.New("trial controller returned a mismatched enrollment")
	}
	public, err := trialprotocol.DecodePublicKey(response.PublicKey)
	if err != nil || response.KeySHA256 != trialprotocol.HashHex(public) {
		return trialprotocol.Enrollment{}, errors.New("trial controller returned a mismatched enrollment")
	}
	return response, nil
}

func (value *Client) Session(ctx context.Context) (trialprotocol.Session, error) {
	var session trialprotocol.Session
	if err := value.do(ctx, http.MethodGet, "/v1/session", nil, &session); err != nil {
		return trialprotocol.Session{}, err
	}
	if session.Protocol != trialprotocol.Protocol || session.TrialID != value.trialID ||
		session.EvidenceSource != value.source {
		return trialprotocol.Session{}, errors.New("trial controller returned an unsupported session")
	}
	switch session.Status {
	case "open", "expired", "sealed", "aborted":
	default:
		return trialprotocol.Session{}, errors.New("trial controller returned an unsupported session status")
	}
	if session.AcceptedEvents < 0 || session.ExpectedSequence != session.AcceptedEvents+1 ||
		!trialprotocol.ValidSHA256(session.HeadHash) || session.ExpiresAt.IsZero() {
		return trialprotocol.Session{}, errors.New("trial controller returned an invalid session position")
	}
	if session.AcceptedEvents == 0 && session.HeadHash != trialprotocol.ZeroHash ||
		session.AcceptedEvents > 0 && (session.HeadHash == trialprotocol.ZeroHash || session.Enrollment == nil) {
		return trialprotocol.Session{}, errors.New("trial controller returned an inconsistent session head")
	}
	if enrollment := session.Enrollment; enrollment != nil {
		public, decodeErr := trialprotocol.DecodePublicKey(enrollment.PublicKey)
		if enrollment.Protocol != trialprotocol.Protocol || enrollment.TrialID != value.trialID ||
			enrollment.CapabilityID != value.capabilityID || enrollment.AdapterID != value.adapterID ||
			enrollment.AdapterTrust != trialprotocol.TrustOperatorProvisioned ||
			enrollment.EvidenceSource != value.source || decodeErr != nil ||
			enrollment.KeySHA256 != trialprotocol.HashHex(public) || enrollment.EnrolledAt.IsZero() {
			return trialprotocol.Session{}, errors.New("trial controller returned a mismatched enrollment")
		}
	}
	return session, nil
}

func (value *Client) Submit(ctx context.Context, event trialprotocol.Event) (trialprotocol.Submission, error) {
	if event.ControllerReceipt != nil || event.TrialID != value.trialID ||
		event.CapabilityID != value.capabilityID || event.Evidence.Source != value.source {
		return trialprotocol.Submission{}, errors.New("trial event does not belong to this capability")
	}
	if err := trialprotocol.ValidateEventShape(event); err != nil {
		return trialprotocol.Submission{}, err
	}
	var submission trialprotocol.Submission
	if err := value.do(ctx, http.MethodPost, "/v1/events", event, &submission); err != nil {
		return trialprotocol.Submission{}, err
	}
	if !submission.Accepted || submission.Receipt.EventID != event.ID ||
		submission.Receipt.Protocol != trialprotocol.Protocol || submission.Receipt.TrialID != event.TrialID ||
		submission.Receipt.EventHash != event.Hash || submission.Receipt.Sequence != event.Sequence ||
		submission.Receipt.ReceivedAt.IsZero() {
		return trialprotocol.Submission{}, errors.New("trial controller returned a mismatched receipt")
	}
	return submission, nil
}

func (value *Client) do(ctx context.Context, method, path string, body any, destination any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, method, value.endpoint+path, reader)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+value.token)
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := value.http.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return err
	}
	if len(raw) == 0 || len(raw) > maxResponseBytes {
		return errors.New("trial controller response is empty or too large")
	}
	if err := canonical.ValidateUniqueJSONKeys(raw); err != nil {
		return errors.New("trial controller response contains ambiguous JSON")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		code := ""
		var failure struct {
			Detail struct {
				Code string `json:"code"`
			} `json:"detail"`
		}
		if json.Unmarshal(raw, &failure) == nil {
			code = failure.Detail.Code
		}
		return &APIError{Status: response.StatusCode, Code: code}
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return errors.New("trial controller response is invalid")
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("trial controller response has trailing JSON")
	}
	return nil
}

// provisionIdentity is only used while constructing enrollment. It keeps the
// private capability token out of exported protocol objects.
func (value *Client) provisionIdentity() trialprotocol.Provision {
	// The full provision is retained through these private fields instead of
	// being reconstructed from untrusted session responses.
	return trialprotocol.Provision{
		Protocol: trialprotocol.Protocol, TrialID: value.trialID,
		CapabilityID: value.capabilityID, AdapterID: value.adapterID,
		AdapterTrust:   trialprotocol.TrustOperatorProvisioned,
		EvidenceSource: value.source, CapabilityToken: value.token,
	}
}

// Adapter owns one enrolled key and extends the controller's accepted hash
// chain. Call Sync before building events and persist a signed event until
// Submit returns a receipt so an ambiguous network failure can be retried.
type Adapter struct {
	client     *Client
	provision  trialprotocol.Provision
	privateKey ed25519.PrivateKey
	sequence   int
	head       string
}

func NewAdapter(client *Client, provision trialprotocol.Provision, privateKey ed25519.PrivateKey) (*Adapter, error) {
	if client == nil || validatePrivateKey(privateKey) != nil {
		return nil, errors.New("trial client and adapter private key are required")
	}
	if err := trialprotocol.ValidateProvision(provision); err != nil {
		return nil, err
	}
	if client.token != provision.CapabilityToken {
		return nil, errors.New("trial client does not belong to the supplied provision")
	}
	if client.trialID != provision.TrialID || client.capabilityID != provision.CapabilityID ||
		client.adapterID != provision.AdapterID || client.source != provision.EvidenceSource {
		return nil, errors.New("trial client does not belong to the supplied provision")
	}
	return &Adapter{
		client: client, provision: provision, privateKey: append(ed25519.PrivateKey(nil), privateKey...),
		sequence: 1, head: trialprotocol.ZeroHash,
	}, nil
}

func (value *Adapter) Enroll(ctx context.Context) (trialprotocol.Enrollment, error) {
	return value.client.Enroll(ctx, value.privateKey.Public().(ed25519.PublicKey))
}

func (value *Adapter) Sync(ctx context.Context) (trialprotocol.Session, error) {
	session, err := value.client.Session(ctx)
	if err != nil {
		return trialprotocol.Session{}, err
	}
	if session.Status != "open" {
		return trialprotocol.Session{}, fmt.Errorf("trial is %s", session.Status)
	}
	if session.ExpectedSequence < 1 || !trialprotocol.ValidSHA256(session.HeadHash) || session.ExpiresAt.IsZero() {
		return trialprotocol.Session{}, errors.New("trial session head is invalid")
	}
	value.sequence, value.head = session.ExpectedSequence, session.HeadHash
	return session, nil
}

func (value *Adapter) Build(observation Observation) (trialprotocol.Event, error) {
	if value.sequence < 1 || !trialprotocol.ValidSHA256(value.head) {
		return trialprotocol.Event{}, errors.New("adapter chain state is unavailable; sync first")
	}
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return trialprotocol.Event{}, err
	}
	return trialprotocol.SignEvent(value.privateKey, trialprotocol.Event{
		Protocol: trialprotocol.Protocol, Sequence: value.sequence, ID: uuid.NewString(),
		TrialID: value.provision.TrialID, CapabilityID: value.provision.CapabilityID,
		Nonce: hex.EncodeToString(nonce), Arm: observation.Arm, ExecutionID: observation.ExecutionID,
		Stage: observation.Stage, Action: observation.Action,
		ArtifactID: observation.ArtifactID, ArtifactSHA256: observation.ArtifactSHA256,
		Evidence: trialprotocol.Evidence{
			Source: value.provision.EvidenceSource, Method: observation.EvidenceMethod,
			Reference: observation.EvidenceReference,
		},
		ObservedAt: observation.ObservedAt, PreviousHash: value.head,
	})
}

func (value *Adapter) Submit(ctx context.Context, event trialprotocol.Event) (trialprotocol.Submission, error) {
	submission, err := value.client.Submit(ctx, event)
	if err != nil {
		return trialprotocol.Submission{}, err
	}
	if submission.Receipt.Sequence >= value.sequence {
		value.sequence = submission.Receipt.Sequence + 1
		value.head = submission.Receipt.EventHash
	}
	return submission, nil
}

func LoadOrCreateIdentity(path string, provision trialprotocol.Provision) (ed25519.PrivateKey, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("adapter identity path is required")
	}
	if err := trialprotocol.ValidateProvision(provision); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if err == nil {
		return decodeIdentity(raw, provision, path)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	identity := Identity{
		Protocol: trialprotocol.Protocol, TrialID: provision.TrialID, AdapterID: provision.AdapterID,
		PrivateKey: base64.RawStdEncoding.EncodeToString(privateKey),
	}
	encoded, err := json.MarshalIndent(identity, "", "  ")
	if err != nil {
		return nil, err
	}
	encoded = append(encoded, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			raw, readErr := os.ReadFile(path)
			if readErr != nil {
				return nil, readErr
			}
			return decodeIdentity(raw, provision, path)
		}
		return nil, err
	}
	cleanup := true
	defer func() {
		_ = file.Close()
		if cleanup {
			_ = os.Remove(path)
		}
	}()
	written, err := file.Write(encoded)
	if err != nil {
		return nil, err
	}
	if written != len(encoded) {
		return nil, io.ErrShortWrite
	}
	if err := file.Sync(); err != nil {
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	cleanup = false
	return privateKey, nil
}

func decodeIdentity(raw []byte, provision trialprotocol.Provision, path string) (ed25519.PrivateKey, error) {
	if len(raw) == 0 || len(raw) > maxIdentityBytes {
		return nil, errors.New("adapter identity file is empty or too large")
	}
	if err := canonical.ValidateUniqueJSONKeys(raw); err != nil {
		return nil, errors.New("adapter identity file contains ambiguous JSON")
	}
	var identity Identity
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&identity); err != nil {
		return nil, errors.New("adapter identity file is invalid")
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, errors.New("adapter identity file has trailing JSON")
	}
	if identity.Protocol != trialprotocol.Protocol || identity.TrialID != provision.TrialID ||
		identity.AdapterID != provision.AdapterID {
		return nil, errors.New("adapter identity belongs to another trial or adapter")
	}
	privateKey, err := base64.RawStdEncoding.DecodeString(identity.PrivateKey)
	if err != nil || validatePrivateKey(ed25519.PrivateKey(privateKey)) != nil {
		return nil, errors.New("adapter private key is invalid")
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return nil, fmt.Errorf("protect adapter identity file: %w", err)
	}
	return ed25519.PrivateKey(privateKey), nil
}

func validatePrivateKey(privateKey ed25519.PrivateKey) error {
	if len(privateKey) != ed25519.PrivateKeySize {
		return errors.New("adapter private key has an invalid length")
	}
	derived := ed25519.NewKeyFromSeed(privateKey[:ed25519.SeedSize])
	if !bytes.Equal(derived, privateKey) {
		return errors.New("adapter private key does not match its public half")
	}
	return nil
}
