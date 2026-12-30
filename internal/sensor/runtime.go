package sensor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Coff0xc/sahara/internal/agentmark"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/controlclient"
	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/narrative"
	"github.com/Coff0xc/sahara/internal/persona"
	"github.com/Coff0xc/sahara/internal/privacy"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/simflow"
	"github.com/Coff0xc/sahara/internal/siteprocess"
	"github.com/Coff0xc/sahara/internal/swarm"
	"github.com/Coff0xc/sahara/internal/traffic"

	"github.com/google/uuid"
)

const (
	defaultSyncInterval = 5 * time.Second
	policyStaleAfter    = 30 * time.Second
	maxControlResponse  = api.MaxEventBody
	maxReplayAttempts   = 50
	replayStartBudget   = time.Second
	payloadRetryDelay   = time.Minute
)

var peerPattern = regexp.MustCompile(`^[a-f0-9]{24}$`)

type Directive struct {
	SensorID  string  `json:"sensor_id"`
	PeerRef   string  `json:"peer_ref"`
	ExpiresAt float64 `json:"expires_at"`
}

type directiveEnvelope struct {
	Items      []Directive `json:"items"`
	ServerTime float64     `json:"server_time"`
}

type Metrics struct {
	Connections int64 `json:"connections"`
	Commands    int64 `json:"commands"`
	Rejected    int64 `json:"rejected"`
	Errors      int64 `json:"errors"`
}

type heartbeatInput struct {
	LedgerScope     string                      `json:"ledger_scope,omitempty"`
	BusinessCommits *swarm.BusinessCommits      `json:"business_commits,omitempty"`
	SwarmSlots      *int                        `json:"swarm_slots,omitempty"`
	Swarm           *swarm.Report               `json:"swarm,omitempty"`
	SensorID        string                      `json:"sensor_id"`
	Pending         int                         `json:"pending"`
	Terminal        *Metrics                    `json:"terminal,omitempty"`
	Workflow        *model.WorkflowCapabilities `json:"workflow,omitempty"`
	Queue           *model.QueueUsage           `json:"queue,omitempty"`
	Traffic         traffic.Snapshot            `json:"listener_traffic,omitempty"`
	PolicyReceipt   *model.PolicyReceipt        `json:"policy_receipt,omitempty"`
	Protocols       *model.ProtocolHealth       `json:"protocol_health,omitempty"`
}

// ScenarioRoute is a declared downstream target. Virtual clients may only
// reach hosts listed here; there is no arbitrary network path.
type ScenarioRoute struct {
	Role  string
	Port  int
	Files map[string]string
}

type Runtime struct {
	simFlow                    *simflow.Ledger
	swarm                      swarmRuntime
	indicators                 atomic.Pointer[agentmark.Program]
	Config                     config.Config
	WorkflowBuild              string
	LureReport                 func() map[string]any          `json:"-"`
	ProtocolServices           func() []model.ProtocolService `json:"-"`
	ScenarioRoutes             map[string]ScenarioRoute
	Outbox                     *delivery.Outbox
	Persona                    persona.Persona
	Credentials                []scenario.Credential
	Client                     *http.Client
	Limiter                    *delivery.RateLimiter
	Metrics                    Metrics
	Traffic                    traffic.Meter
	reportTraffic              bool // protected by operation
	reportPilot                bool // negotiated on the same serialized heartbeat
	reportSwarmSlots           bool
	reportBusinessCommits      bool // negotiated on serialized HTTP heartbeats
	reportLedgerScope          bool
	reportPolicyReceipt        bool
	reportReadBatches          bool // negotiated by the current HTTP heartbeat
	reportProtocols            bool // registered HTTP role only
	reportLocalModels          bool
	modelUsage                 [model.LocalModelCount]localModelUsage
	Failures                   atomic.Uint64
	replayFailures             atomic.Uint64
	BlockedCount               atomic.Uint64
	Inflight                   atomic.Int64
	LastError                  atomic.Value `json:"-"`
	LifecycleRateLimited       atomic.Uint64
	LifecycleCaptureFailures   atomic.Uint64
	HTTPPassiveQueued          atomic.Uint64
	HTTPPassiveQueueFailures   atomic.Uint64
	HTTPPassiveQueueFull       atomic.Uint64
	HTTPPassiveCaptureFailures atomic.Uint64
	listening                  atomic.Bool
	controlRefreshes           atomic.Uint64

	operation              chan struct{}
	replaySlot             int
	waitingMu              sync.Mutex
	waiting                map[uuid.UUID]chan model.Reply
	mcpSessions            mcpSessions
	stateMu                sync.RWMutex
	policy                 model.Policy
	seen                   time.Time
	policySource           string
	scenarioSHA256         string
	scenarioWorkflowSHA256 string
	scenarioID             string
	scenarioRevision       int
	cachedPolicyValid      bool
	directives             map[string]Directive
	narrativePack          *narrative.Pack
	narrativeProfile       string
	scenarioBundle         *scenario.Bundle
	scenarioRoleID         string

	trustedProxies  api.TrustedProxies
	requiredProxies api.TrustedProxies

	metricsMu sync.Mutex
	now       func() time.Time
	interval  time.Duration
}

func (value *Runtime) syncInterval() time.Duration {
	if value.interval > 0 {
		return value.interval
	}
	return defaultSyncInterval
}

func New(ctx context.Context, cfg config.Config, outboxName string) (*Runtime, error) {
	proxies, requiredProxies, err := api.ParseProxyConfiguration(cfg.TrustedProxyCIDRs, cfg.ManagedProxyCIDRs, cfg.RequiredProxyCIDRs)
	if err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if err := cfg.RequireSecrets("sensor"); err != nil {
		return nil, err
	}
	if outboxName == "" || filepath.Base(outboxName) != outboxName {
		return nil, errors.New("outbox file name must be a basename")
	}
	client, err := controlclient.New(cfg)
	if err != nil {
		return nil, err
	}
	if err := siteprocess.GuardClient(ctx, client); err != nil {
		return nil, err
	}
	ledger, err := openSimFlow(cfg)
	if err != nil {
		client.CloseIdleConnections()
		return nil, err
	}
	outbox, err := delivery.OpenOutbox(ctx, filepath.Join(cfg.StateDir, outboxName), cfg.SpoolLimit)
	if err != nil {
		client.CloseIdleConnections()
		if ledger != nil {
			_ = ledger.Close()
		}
		return nil, err
	}
	scene := persona.FromSettings(cfg.PrivacyKey, cfg.AuditKey, cfg.PersonaSeed, cfg.SSHPort, cfg.HTTPPort)
	value := &Runtime{
		Config: cfg, Outbox: outbox, simFlow: ledger,
		Persona: scene,
		Client:  client, Limiter: delivery.NewRateLimiter(cfg.RequestsPerMinute),
		policy: model.Policy{Version: 1, Mode: "paused"}, directives: map[string]Directive{},
		policySource: "cold", scenarioSHA256: noScenarioDigest(),
		now: time.Now, operation: make(chan struct{}, 1), waiting: map[uuid.UUID]chan model.Reply{},
	}
	if err := value.buildNarrativeLocked(""); err != nil {
		_ = value.Close()
		return nil, err
	}
	value.trustedProxies = proxies
	value.requiredProxies = requiredProxies
	value.restoreCachedPolicy()
	return value, nil
}

// ActiveNarrative returns the currently active web narrative pack, if any.
func (value *Runtime) ActiveNarrative() *narrative.Pack {
	value.stateMu.RLock()
	defer value.stateMu.RUnlock()
	now := time.Now()
	if value.now != nil {
		now = value.now()
	}
	age := now.Sub(value.seen)
	if value.policySource != "control" || age < 0 || age > policyStaleAfter ||
		(value.policy.ExpiresAt != nil && *value.policy.ExpiresAt <= float64(now.Unix())) {
		return nil
	}
	return value.narrativePack
}

func (value *Runtime) effectiveNarrativeProfile(policyProfile string) string {
	if policyProfile != "" {
		return policyProfile
	}
	return value.Config.NarrativeProfile
}

func (value *Runtime) buildNarrativeLocked(policyProfile string) error {
	effective := value.effectiveNarrativeProfile(policyProfile)
	if effective == "" {
		value.narrativePack = nil
		value.narrativeProfile = ""
		return nil
	}
	narrativePersona := value.Persona
	if value.scenarioBundle != nil && value.scenarioBundle.Spec.ID != "" {
		narrativePersona = narrativePersona.WithProject(value.scenarioBundle.Spec.ID)
	}
	pack, err := narrative.New(narrative.Config{
		Profile:    effective,
		Persona:    narrativePersona,
		MCPEnabled: value.Config.MCPEnabled,
		Bundle:     value.scenarioBundle,
		RoleID:     value.scenarioRoleID,
	})
	if err != nil {
		return err
	}
	value.narrativePack = pack
	value.narrativeProfile = effective
	return nil
}

// SetScenarioBundle binds scenario credentials and retains the bundle so
// narrative profiles enabled at startup or via control policy hot-reload
// include synthetic bundle keys without mutating the node Persona.
func (value *Runtime) SetScenarioBundle(bundle *scenario.Bundle, roleID string) error {
	digest := noScenarioDigest()
	scenarioID := ""
	scenarioRevision := 0
	var credentials []scenario.Credential
	workflowDigest := ""
	if bundle != nil {
		computed, err := scenario.BundleDigest(bundle)
		if err != nil {
			return errors.New("cannot fingerprint validated scenario bundle")
		}
		digest = computed
		scenarioID = bundle.Spec.ID
		scenarioRevision = bundle.Spec.Revision
		workflowDigest = scenario.WorkflowDigest(bundle.Spec.Workflow)
		credentials = append([]scenario.Credential(nil), bundle.Credentials...)
	}
	value.stateMu.Lock()
	now := time.Now()
	if value.now != nil {
		now = value.now()
	}
	wasControlFresh := value.policySource == "control" && now.Sub(value.seen) >= 0 && now.Sub(value.seen) <= policyStaleAfter &&
		(value.policy.ExpiresAt == nil || *value.policy.ExpiresAt > float64(now.Unix()))
	value.scenarioBundle = bundle
	value.scenarioRoleID = roleID
	value.scenarioSHA256 = digest
	value.scenarioWorkflowSHA256 = workflowDigest
	value.scenarioID = scenarioID
	value.scenarioRevision = scenarioRevision
	value.Credentials = credentials
	value.cachedPolicyValid = false
	if !wasControlFresh {
		value.policy = model.Policy{Version: 1, Mode: "paused"}
		value.seen = time.Time{}
		value.policySource = "cold"
		value.cachedPolicyValid = false
		value.directives = map[string]Directive{}
		if record, err := value.readPolicyCache(now); err == nil {
			value.policy = record.Policy
			value.seen = time.Unix(record.SavedAt, 0)
			value.policySource = "cache"
			value.cachedPolicyValid = true
		}
	}
	err := value.buildNarrativeLocked(value.policy.NarrativeProfile)
	policy, savedAt := value.policy, value.seen
	value.stateMu.Unlock()
	if err == nil && wasControlFresh && value.Config.NodeID != "" {
		cacheErr := value.persistPolicyCache(policy, savedAt)
		value.stateMu.Lock()
		value.cachedPolicyValid = cacheErr == nil
		value.stateMu.Unlock()
	}
	return err
}

// SetLoadedScenario binds the digest and revision for an already validated
// bundle. Terminal runtime setup uses this without changing role credentials.
func (value *Runtime) SetLoadedScenario(bundle *scenario.Bundle) error {
	if bundle == nil {
		return nil
	}
	digest, err := scenario.BundleDigest(bundle)
	if err != nil {
		return errors.New("cannot fingerprint validated scenario bundle")
	}
	value.stateMu.Lock()
	now := time.Now()
	if value.now != nil {
		now = value.now()
	}
	wasControlFresh := value.policySource == "control" && now.Sub(value.seen) >= 0 && now.Sub(value.seen) <= policyStaleAfter &&
		(value.policy.ExpiresAt == nil || *value.policy.ExpiresAt > float64(now.Unix()))
	value.scenarioSHA256 = digest
	value.scenarioWorkflowSHA256 = scenario.WorkflowDigest(bundle.Spec.Workflow)
	value.scenarioID = bundle.Spec.ID
	value.scenarioRevision = bundle.Spec.Revision
	value.cachedPolicyValid = false
	if !wasControlFresh {
		value.policy = model.Policy{Version: 1, Mode: "paused"}
		value.seen = time.Time{}
		value.policySource = "cold"
		value.cachedPolicyValid = false
		value.directives = map[string]Directive{}
		if record, err := value.readPolicyCache(now); err == nil {
			value.policy = record.Policy
			value.seen = time.Unix(record.SavedAt, 0)
			value.policySource = "cache"
			value.cachedPolicyValid = true
		}
	}
	policy, savedAt := value.policy, value.seen
	value.stateMu.Unlock()
	if wasControlFresh && value.Config.NodeID != "" {
		cacheErr := value.persistPolicyCache(policy, savedAt)
		value.stateMu.Lock()
		value.cachedPolicyValid = cacheErr == nil
		value.stateMu.Unlock()
	}
	return nil
}

func NewHTTP(ctx context.Context, cfg config.Config) (*Runtime, error) {
	return New(ctx, cfg, "outbox.db")
}

func NewTerminal(ctx context.Context, cfg config.Config) (*Runtime, error) {
	return New(ctx, cfg, "terminal-outbox.db")
}

func (value *Runtime) Close() error {
	value.Client.CloseIdleConnections()
	if value.simFlow != nil {
		return errors.Join(value.simFlow.Close(), value.Outbox.Close())
	}
	return value.Outbox.Close()
}

func (value *Runtime) Start(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		value.syncLoop(ctx, waitSyncDelay)
	}()
	return done
}

func waitSyncDelay(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (value *Runtime) syncLoop(ctx context.Context, wait func(context.Context, time.Duration) bool) {
	delay := time.Duration(0)
	for {
		if delay > 0 && !wait(ctx, delay) {
			return
		}
		if ctx.Err() != nil {
			return
		}
		beforeRefresh := value.controlRefreshes.Load()
		if err := value.Synchronize(ctx); err != nil {
			delay = nextDelay(delay)
			if value.controlRefreshes.Load() != beforeRefresh {
				// Evidence failures must not stretch the control-state interval
				// to the policy cache's expiration boundary.
				delay = value.syncInterval()
			}
			value.recordFailure(err)
		} else {
			delay = value.syncInterval()
		}
	}
}

func nextDelay(previous time.Duration) time.Duration {
	if previous < time.Second {
		return time.Second
	}
	if previous >= 30*time.Second {
		return 30 * time.Second
	}
	next := previous * 2
	if next > 30*time.Second {
		return 30 * time.Second
	}
	return next
}

func (value *Runtime) Synchronize(ctx context.Context) error {
	if err := value.acquireOperation(ctx); err != nil {
		return err
	}
	defer value.releaseOperation()
	usage, err := value.Outbox.Usage(ctx)
	if err != nil {
		return err
	}
	pending := usage.Ordinary.Depth + usage.Lifecycle.Depth
	var terminal *Metrics
	if strings.HasSuffix(value.Config.SensorID, "-ssh") {
		snapshot := value.MetricsSnapshot()
		terminal = &snapshot
	}
	writeHeartbeat := func(usage model.QueueUsage) error {
		input := heartbeatInput{SensorID: value.Config.SensorID, Pending: usage.Ordinary.Depth + usage.Lifecycle.Depth, Terminal: terminal}
		if value.Config.NodeID != "" {
			usage.ReplayFailure = value.replayFailures.Load()
			input.Queue = &usage
		}
		if value.WorkflowBuild != "" && value.Config.NodeID != "" && (terminal != nil || strings.HasSuffix(value.Config.SensorID, "-http")) {
			enabled := value.Config.HTTPJobEnabled
			if terminal != nil {
				enabled = value.Config.SSHJobEnabled
			}
			input.Workflow = &model.WorkflowCapabilities{Version: value.WorkflowBuild,
				Listening: value.listening.Load(), Workflow: enabled,
				Chain: value.Config.WorkflowChainEnabled, MCP: terminal == nil && value.Config.MCPEnabled}
		}
		return value.sendHeartbeat(ctx, input)
	}
	if err := writeHeartbeat(usage); err != nil {
		return err
	}
	policyBody, err := value.controlRequest(ctx, http.MethodGet, "/internal/v1/policy", nil)
	if err != nil {
		return err
	}
	var policy model.Policy
	if err := decodeStrict(policyBody, &policy); err != nil || !validPolicy(policy) {
		return errors.New("control returned an invalid policy")
	}
	directivesBody, err := value.controlRequest(ctx, http.MethodGet, "/internal/v1/directives", nil)
	if err != nil {
		return err
	}
	var envelope directiveEnvelope
	if err := decodeStrict(directivesBody, &envelope); err != nil {
		return errors.New("control returned invalid directives")
	}
	directives := map[string]Directive{}
	now := value.now().Unix()
	for _, item := range envelope.Items {
		if !peerPattern.MatchString(item.PeerRef) || item.ExpiresAt <= float64(now) || item.ExpiresAt > float64(now)+8*86400 {
			return errors.New("control returned an invalid directive")
		}
		if value.Config.NodeID != "" && item.SensorID != value.Config.NodeID+"-http" && item.SensorID != value.Config.NodeID+"-ssh" {
			return errors.New("control returned a directive for another node")
		}
		// The control response includes both transports belonging to the node.
		if item.SensorID != value.Config.SensorID {
			continue
		}
		directives[item.SensorID+":"+item.PeerRef] = item
	}
	value.stateMu.Lock()
	if value.effectiveNarrativeProfile(policy.NarrativeProfile) != value.narrativeProfile {
		if err := value.buildNarrativeLocked(policy.NarrativeProfile); err != nil {
			value.stateMu.Unlock()
			return err
		}
	}
	value.policy = policy
	value.directives = directives
	value.seen = value.now()
	value.policySource = "control"
	value.cachedPolicyValid = false
	savedAt := value.seen
	value.stateMu.Unlock()
	if value.Config.NodeID != "" {
		if err := value.persistPolicyCache(policy, savedAt); err != nil {
			slog.Warn("node_policy_cache_write_failed", "component", "sensor", "error_class", "storage")
		} else {
			value.stateMu.Lock()
			value.cachedPolicyValid = true
			value.stateMu.Unlock()
		}
	}
	value.controlRefreshes.Add(1)
	// Updating policy before replay lets a throttled evidence endpoint recover a paused node.
	flushErr := value.flushLocked(ctx)
	current, err := value.Outbox.Usage(ctx)
	if err != nil {
		return errors.Join(flushErr, err)
	}
	remaining := current.Ordinary.Depth + current.Lifecycle.Depth
	var heartbeatErr error
	if remaining != pending || (flushErr != nil && value.Config.NodeID != "") {
		heartbeatErr = writeHeartbeat(current)
	}
	if terminal != nil {
		terminalErr := value.writeTerminalHealth(ctx, remaining)
		value.reportLoadedScenario(ctx)
		return errors.Join(flushErr, heartbeatErr, terminalErr)
	}
	value.reportLoadedScenario(ctx)
	var readsErr error
	if heartbeatErr == nil && value.reportReadBatches {
		readsErr = value.flushReadBatches(ctx)
	}
	return errors.Join(flushErr, heartbeatErr, readsErr)
}

type scenarioLoadedReport struct {
	ScenarioID     string `json:"scenario_id"`
	Revision       int    `json:"revision"`
	SHA256         string `json:"sha256"`
	WorkflowSHA256 string `json:"workflow_sha256,omitempty"`
}

// reportLoadedScenario is best-effort and does not block policy refresh or
// durable event delivery when no admin assignment exists.
func (value *Runtime) reportLoadedScenario(ctx context.Context) {
	value.stateMu.RLock()
	report := scenarioLoadedReport{ScenarioID: value.scenarioID, Revision: value.scenarioRevision,
		SHA256: value.scenarioSHA256, WorkflowSHA256: value.scenarioWorkflowSHA256}
	value.stateMu.RUnlock()
	if report.ScenarioID == "" {
		return
	}
	body, err := json.Marshal(report)
	if err != nil {
		slog.Warn("scenario_deployment_report_failed", "component", "sensor", "error_class", "encode")
		return
	}
	if _, err := value.controlRequest(ctx, http.MethodPost, "/internal/v1/scenario/report", body); err != nil {
		slog.Warn("scenario_deployment_report_failed", "component", "sensor", "error_class", "control")
	}
}

func validPolicy(value model.Policy) bool {
	return value.Version >= 1 && value.SamplePercent >= 0 && value.SamplePercent <= 100 &&
		(value.Mode == "observe" || value.Mode == "adaptive" || value.Mode == "paused") &&
		model.ValidNarrativeProfile(value.NarrativeProfile) &&
		(value.ExpiresAt == nil || *value.ExpiresAt > 0)
}

func decodeStrict(raw []byte, destination any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("trailing JSON document")
	}
	return nil
}

func (value *Runtime) controlRequest(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	return controlclient.Do(ctx, value.Config, value.Client, method, path, body, maxControlResponse)
}

func (value *Runtime) exchange(ctx context.Context, observation model.Observation) (model.Reply, error) {
	// Go 2.0.0 labeled virtual HTTP fetches inside SSH as HTTP evidence.
	// Persist the corrected envelope before sending so a lost acknowledgement
	// cannot create a different fingerprint on the next retry.
	if strings.HasSuffix(value.Config.SensorID, "-ssh") && observation.SensorID == value.Config.SensorID &&
		observation.Transport == "ssh" && observation.Method == "SSH" && observation.Respond && observation.Evidence != "" {
		if _, err := fernet.ParseKey(value.Config.EvidenceKey); err != nil {
			return model.Reply{}, err
		}
		opened, err := evidence.Open(value.Config.EvidenceKey, observation.Evidence)
		// A retained item can use a retired key after node.env is updated. Send
		// its original ciphertext to control's keyring; only an authenticated
		// successful control reply removes it from the durable queue.
		if err == nil && opened.Protocol == "http" && opened.Version == 1 && opened.EventID == observation.EventID &&
			opened.SensorID == observation.SensorID && strings.HasPrefix(opened.Summary, "GET ") &&
			privacy.Digest(value.Config.PrivacyKey, opened.PeerIP, 24) == observation.PeerRef {
			opened.Protocol = observation.Transport
			body, err := json.Marshal(opened)
			if err != nil {
				return model.Reply{}, err
			}
			key, err := fernet.ParseKey(value.Config.EvidenceKey)
			if err != nil {
				return model.Reply{}, err
			}
			observation.Evidence, err = key.Encrypt(body)
			if err != nil {
				return model.Reply{}, err
			}
			if err := value.Outbox.UpdateEvidence(ctx, observation.EventID.String(), observation.Evidence); err != nil {
				return model.Reply{}, err
			}
			slog.Info("legacy_ssh_evidence_repaired", "component", "sensor")
		}
	}
	payload, err := json.Marshal(observation)
	if err != nil {
		return model.Reply{}, err
	}
	raw, err := value.controlRequest(ctx, http.MethodPost, "/internal/v1/interact", payload)
	if err != nil {
		return model.Reply{}, err
	}
	var reply model.Reply
	if err := decodeStrict(raw, &reply); err != nil {
		return model.Reply{}, fmt.Errorf("invalid control reply: %w", err)
	}
	if err := reply.Validate(); err != nil {
		return model.Reply{}, fmt.Errorf("invalid control reply: %w", err)
	}
	if err := value.Outbox.Remove(ctx, observation.EventID.String()); err != nil {
		return model.Reply{}, err
	}
	return reply, nil
}

func (value *Runtime) flushLocked(ctx context.Context) error {
	_, _, err := value.replayLocked(ctx, uuid.Nil)
	return err
}

func (value *Runtime) Deliver(ctx context.Context, observation model.Observation) (model.Reply, error) {
	reply, _, err := value.deliver(ctx, observation)
	return reply, err
}

// Recording reports the strongest durability boundary confirmed to this caller.
// A concurrent flusher may have delivered a locally accepted event by now.
type Recording int

const (
	NotRecorded Recording = iota
	RecordedLocally
	RecordedAtCenter
)

func (value *Runtime) deliver(ctx context.Context, observation model.Observation) (model.Reply, Recording, error) {
	return value.deliverWithAdmission(ctx, ctx, observation)
}

// Explicit cancellation of a synthetic read must not interrupt admission to
// the durable outbox. Other callers use their original context for both steps.
func (value *Runtime) deliverWithAdmission(ctx, admission context.Context, observation model.Observation) (_ model.Reply, _ Recording, deliveryErr error) {
	return value.deliverWithPut(ctx, admission, observation, value.Outbox.PutVerified)
}

func (value *Runtime) deliverWithPut(ctx, admission context.Context, observation model.Observation,
	put func(context.Context, model.Observation) error) (_ model.Reply, _ Recording, deliveryErr error) {
	if observation.Respond {
		defer func() {
			if deliveryErr == nil {
				return
			}
			// The request deadline may already have elapsed. Recording this
			// local aggregate is best-effort and cannot change the reply.
			logCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 250*time.Millisecond)
			defer cancel()
			if err := value.Outbox.RecordUnavailableResponse(logCtx); err != nil {
				slog.Warn("collector_recovery_counter_unavailable", "component", "sensor")
			}
		}()
	}
	completed := make(chan model.Reply, 1)
	value.waitingMu.Lock()
	if _, exists := value.waiting[observation.EventID]; exists {
		value.waitingMu.Unlock()
		return model.FallbackReply(), NotRecorded, errors.New("observation already has a waiting caller")
	}
	value.waiting[observation.EventID] = completed
	value.waitingMu.Unlock()
	defer func() {
		value.waitingMu.Lock()
		delete(value.waiting, observation.EventID)
		value.waitingMu.Unlock()
	}()
	if err := put(admission, observation); err != nil {
		return model.Reply{}, NotRecorded, err
	}
	if err := value.acquireOperation(ctx); err != nil {
		select {
		case reply := <-completed:
			return reply, RecordedAtCenter, nil
		default:
		}
		return model.FallbackReply(), RecordedLocally, err
	}
	defer value.releaseOperation()
	select {
	case reply := <-completed:
		return reply, RecordedAtCenter, nil
	default:
	}
	reply, delivered, err := value.replayLocked(ctx, observation.EventID)
	if delivered {
		return reply, RecordedAtCenter, nil
	}
	return model.FallbackReply(), RecordedLocally, errors.Join(err, errors.New("observation remains queued"))
}

func (value *Runtime) acquireOperation(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case value.operation <- struct{}{}:
		if err := ctx.Err(); err != nil {
			value.releaseOperation()
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (value *Runtime) releaseOperation() { <-value.operation }

func (value *Runtime) replayLocked(ctx context.Context, target uuid.UUID) (model.Reply, bool, error) {
	started := time.Now()
	blocked := map[delivery.Lane]bool{}
	var replayErr error
	for attempts := 0; attempts < maxReplayAttempts && (!blocked[delivery.OrdinaryLane] || !blocked[delivery.LifecycleLane]); {
		if err := ctx.Err(); err != nil {
			return model.Reply{}, false, errors.Join(replayErr, err)
		}
		// A slow valid request may finish. The elapsed budget only prevents
		// starting more work; it never makes the first item fail forever.
		if attempts > 0 && time.Since(started) >= replayStartBudget {
			break
		}
		lane := delivery.OrdinaryLane
		if value.replaySlot == 4 {
			lane = delivery.LifecycleLane
		}
		value.replaySlot = (value.replaySlot + 1) % 5
		if blocked[lane] {
			continue
		}
		observation, found, err := value.Outbox.Next(ctx, lane, value.now())
		if err != nil {
			var stored *delivery.StoredRecordError
			if !errors.As(err, &stored) {
				return model.Reply{}, false, errors.Join(replayErr, err)
			}
			attempts++
			value.replayFailures.Add(1)
			if deferErr := value.deferPayload(ctx, stored.ID, 0); deferErr != nil {
				return model.Reply{}, false, errors.Join(replayErr, err, deferErr)
			}
			replayErr = errors.Join(replayErr, err)
			continue
		}
		if !found {
			blocked[lane] = true
			continue
		}
		attempts++
		reply, err := value.exchange(ctx, observation)
		if err != nil {
			value.replayFailures.Add(1)
			replayErr = errors.Join(replayErr, err)
			var status *controlclient.StatusError
			var stored *delivery.StoredRecordError
			if errors.As(err, &stored) {
				if deferErr := value.deferPayload(ctx, stored.ID, 0); deferErr != nil {
					return model.Reply{}, false, errors.Join(replayErr, deferErr)
				}
			} else if errors.As(err, &status) && (status.Status == http.StatusBadRequest ||
				status.Status == http.StatusConflict || status.Status == http.StatusUnprocessableEntity) {
				if deferErr := value.deferPayload(ctx, observation.EventID.String(), status.Status); deferErr != nil {
					return model.Reply{}, false, errors.Join(replayErr, deferErr)
				}
			} else if errors.As(err, &status) && (status.Status == http.StatusTooManyRequests || status.Status == http.StatusServiceUnavailable) {
				if retryErr := value.Outbox.RetryLater(ctx, observation.EventID.String(), status.Status, status.RetryAfter, value.now()); retryErr != nil {
					return model.Reply{}, false, errors.Join(replayErr, retryErr)
				}
				blocked[lane] = true
			} else {
				// Endpoint, credentials and capacity failures retain the head
				// for retry without blocking the other traffic class.
				blocked[lane] = true
			}
			continue
		}
		value.waitingMu.Lock()
		if completed := value.waiting[observation.EventID]; completed != nil {
			select {
			case completed <- reply:
			default:
			}
		}
		value.waitingMu.Unlock()
		if observation.EventID == target {
			return reply, true, nil
		}
	}
	return model.Reply{}, false, replayErr
}

func (value *Runtime) deferPayload(ctx context.Context, id string, status int) error {
	if err := value.Outbox.Defer(ctx, id, status, value.now().Add(payloadRetryDelay)); err != nil {
		return err
	}
	value.Increment("errors")
	slog.Warn("sensor_payload_retry_deferred", "component", "sensor", "status", status)
	return nil
}

func (value *Runtime) Observation(peer, sessionKey, transport string, target model.Target,
	signals []model.Signal, method model.Method, canary string) model.Observation {
	if signals == nil {
		signals = []model.Signal{}
	}
	return model.Observation{
		EventID: uuid.New(), SensorID: value.Config.SensorID,
		SessionKey: sessionKey, PeerRef: privacy.Digest(value.Config.PrivacyKey, peer, 24),
		Transport: transport, Target: target, Signals: signals, Method: method, Canary: canary,
		Respond: transport == "http",
	}
}

func (value *Runtime) Record(ctx context.Context, peer string, observation model.Observation, summary, raw string, terminal *model.TerminalCapture) error {
	_, err := value.RecordWithStatus(ctx, peer, observation, summary, raw, terminal)
	return err
}

func (value *Runtime) RecordWithStatus(ctx context.Context, peer string, observation model.Observation, summary, raw string, terminal *model.TerminalCapture) (Recording, error) {
	sealed, err := evidence.Capture(value.Config.EvidenceKey, peer, observation.Transport, summary, raw, observation.EventID, observation.SensorID, terminal)
	if err != nil {
		return NotRecorded, err
	}
	observation.Evidence = sealed
	_, status, err := value.deliver(ctx, observation)
	return status, err
}

// correlationRef links one planted credential across nodes and protocols. The
// cluster-wide key is preferred; PrivacyKey is per-node and kept only as a
// documented single-node fallback.
func (value *Runtime) CorrelationRef(credentialID string) string {
	key := value.Config.CorrelationKey
	if key == "" {
		key = value.Config.PrivacyKey
	}
	if credentialID == "" || key == "" {
		return ""
	}
	return privacy.CredentialRef(key, credentialID)
}

// CorrelationScheme names the derivation behind CorrelationRef. A fallback
// deployment is explicitly marked so a chain can never silently look complete.
func (value *Runtime) CorrelationScheme() string {
	if value.Config.CorrelationKey != "" {
		return model.KeySchemeDerived
	}
	return model.KeySchemeFallback
}

func (value *Runtime) Blocked(peer string) bool {
	peerRef := privacy.Digest(value.Config.PrivacyKey, peer, 24)
	return value.BlockedRef(peerRef)
}

func (value *Runtime) BlockedRef(peerRef string) bool {
	value.stateMu.RLock()
	defer value.stateMu.RUnlock()
	item, ok := value.directives[value.Config.SensorID+":"+peerRef]
	return ok && item.ExpiresAt > float64(value.now().Unix())
}

func (value *Runtime) Policy() (model.Policy, bool) {
	value.stateMu.RLock()
	defer value.stateMu.RUnlock()
	policy, state := value.policyAt(value.now())
	return policy, state != "paused"
}

// Called with stateMu held so the reported source and effective policy refer
// to the same cached value and clock reading.
func (value *Runtime) policyAt(now time.Time) (model.Policy, string) {
	age := now.Sub(value.seen)
	if value.policySource == "control" && age >= 0 && age <= policyStaleAfter {
		if value.policy.ExpiresAt == nil || *value.policy.ExpiresAt > float64(now.Unix()) {
			return value.policy, "live"
		}
	}
	if value.cachedPolicyValid && age >= 0 && age <= policyCacheMaxAge &&
		(value.policy.ExpiresAt == nil || *value.policy.ExpiresAt > float64(now.Unix())) {
		return conservativePolicy(value.policy), "cached"
	}
	return model.Policy{Version: max(1, value.policy.Version), Mode: "paused"}, "paused"
}

func (value *Runtime) policyReceipt() *model.PolicyReceipt {
	value.stateMu.RLock()
	defer value.stateMu.RUnlock()
	policy, state := value.policyAt(value.now())
	return &model.PolicyReceipt{Policy: policy, State: state}
}

func (value *Runtime) Paused() bool {
	policy, fresh := value.Policy()
	return !fresh || !value.ControlFresh() || policy.Mode == "paused"
}

func (value *Runtime) Healthy() bool {
	return value.ControlFresh() && value.Inflight.Load() < 64
}

// ControlFresh is true only for a recently validated live control response.
// A valid cached policy is a degraded safety hint, never control-plane health.
func (value *Runtime) ControlFresh() bool {
	value.stateMu.RLock()
	defer value.stateMu.RUnlock()
	age := value.now().Sub(value.seen)
	return value.policySource == "control" && age >= 0 && age <= policyStaleAfter &&
		(value.policy.ExpiresAt == nil || *value.policy.ExpiresAt > float64(value.now().Unix()))
}

func (value *Runtime) PolicySource() string {
	value.stateMu.RLock()
	defer value.stateMu.RUnlock()
	age := value.now().Sub(value.seen)
	usable := age >= 0 && age <= policyCacheMaxAge &&
		(value.policy.ExpiresAt == nil || *value.policy.ExpiresAt > float64(value.now().Unix()))
	if value.policySource == "control" && value.now().Sub(value.seen) > policyStaleAfter &&
		usable && value.cachedPolicyValid {
		return "cache"
	}
	if value.policySource == "cache" && !usable {
		return "expired"
	}
	if value.policySource == "control" && !value.ControlFreshLocked() {
		return "stale"
	}
	return value.policySource
}

func (value *Runtime) ControlFreshLocked() bool {
	age := value.now().Sub(value.seen)
	return value.policySource == "control" && age >= 0 && age <= policyStaleAfter &&
		(value.policy.ExpiresAt == nil || *value.policy.ExpiresAt > float64(value.now().Unix()))
}

func (value *Runtime) restoreCachedPolicy() {
	record, err := value.readPolicyCache(value.now())
	if err != nil {
		return
	}
	value.stateMu.Lock()
	value.policy = record.Policy
	value.seen = time.Unix(record.SavedAt, 0)
	value.policySource = "cache"
	value.cachedPolicyValid = true
	value.directives = map[string]Directive{}
	_ = value.buildNarrativeLocked("")
	value.stateMu.Unlock()
}

func (value *Runtime) MetricsSnapshot() Metrics {
	value.metricsMu.Lock()
	defer value.metricsMu.Unlock()
	return value.Metrics
}

func (value *Runtime) Increment(field string) {
	value.metricsMu.Lock()
	defer value.metricsMu.Unlock()
	switch field {
	case "connections":
		value.Metrics.Connections++
	case "commands":
		value.Metrics.Commands++
	case "rejected":
		value.Metrics.Rejected++
	case "errors":
		value.Metrics.Errors++
	}
}

func (value *Runtime) SetConnections(count int64) {
	value.metricsMu.Lock()
	value.Metrics.Connections = count
	value.metricsMu.Unlock()
}

func (value *Runtime) recordFailure(err error) {
	value.Failures.Add(1)
	value.LastError.Store(safeError(err))
	slog.Warn("node_control_unavailable", "component", "sensor", "delivery", "queued", "error_class", "control")
}

func safeError(err error) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, delivery.ErrQueueFull):
		return "queue_full"
	default:
		return "unavailable"
	}
}

type terminalHealth struct {
	Updated                  float64             `json:"updated"`
	Pending                  int                 `json:"pending"`
	DeliveryFailures         uint64              `json:"delivery_failures"`
	Terminal                 Metrics             `json:"terminal"`
	Listening                bool                `json:"listening"`
	Queue                    delivery.QueueStats `json:"queue"`
	LifecycleRateLimited     uint64              `json:"lifecycle_rate_limited"`
	LifecycleCaptureFailures uint64              `json:"lifecycle_capture_failures"`
}

func (value *Runtime) SetListening(listening bool) { value.listening.Store(listening) }

func (value *Runtime) LifecycleAdmissionLimited() {
	count := value.LifecycleRateLimited.Add(1)
	if count == 1 || count%128 == 0 {
		slog.Warn("ssh_lifecycle_admission_limited", "component", "terminal", "connections", count)
	}
}

func (value *Runtime) writeTerminalHealth(ctx context.Context, pending int) error {
	stats, err := value.Outbox.Stats(ctx)
	if err != nil {
		return err
	}
	document := terminalHealth{
		Updated: model.Epoch(value.now()), Pending: pending,
		DeliveryFailures: value.Failures.Load(), Terminal: value.MetricsSnapshot(),
		Listening: value.listening.Load(), Queue: stats,
		LifecycleRateLimited: value.LifecycleRateLimited.Load(), LifecycleCaptureFailures: value.LifecycleCaptureFailures.Load(),
	}
	raw, err := json.Marshal(document)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	temp, err := os.CreateTemp(value.Config.StateDir, ".terminal-health-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	if err := temp.Chmod(0o600); err != nil {
		temp.Close()
		return err
	}
	if _, err := temp.Write(raw); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	target := filepath.Join(value.Config.StateDir, "terminal-health.json")
	if err := os.Rename(name, target); err != nil {
		return err
	}
	return nil
}
