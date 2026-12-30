package control

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/Coff0xc/sahara/internal/agentmark"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/analytics"
	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/engine"
	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/persona"
	"github.com/Coff0xc/sahara/internal/privacy"
	"github.com/Coff0xc/sahara/internal/restore"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/swarm"
	"github.com/Coff0xc/sahara/internal/traffic"
)

type heartbeatInput struct {
	LedgerScope     string                      `json:"ledger_scope,omitempty"`
	BusinessCommits *swarm.BusinessCommits      `json:"business_commits,omitempty"`
	SwarmSlots      *int                        `json:"swarm_slots,omitempty"`
	Swarm           *swarm.Report               `json:"swarm,omitempty"`
	SensorID        string                      `json:"sensor_id"`
	Pending         int                         `json:"pending"`
	Terminal        *TerminalMetrics            `json:"terminal"`
	Workflow        *model.WorkflowCapabilities `json:"workflow"`
	Queue           *model.QueueUsage           `json:"queue,omitempty"`
	Traffic         traffic.Snapshot            `json:"listener_traffic,omitempty"`
	PolicyReceipt   *model.PolicyReceipt        `json:"policy_receipt,omitempty"`
	Protocols       json.RawMessage             `json:"protocol_health,omitempty"`
	AgentDead       *delivery.AgentDeadSummary  `json:"agent_dead,omitempty"`
}

func (value *Server) interact(writer http.ResponseWriter, request *http.Request) {
	var observation model.Observation
	receipt := ingressReceipt{state: refusedIngress}
	backpressured := false
	started := time.Now()
	defer func() {
		if value.telemetryMeter.record(receipt) && !backpressured {
			value.tryFlushIngress()
		}
	}()
	if !api.DecodeJSON(writer, request, &observation, api.MaxEventBody) {
		return
	}
	if err := observation.Validate(); err != nil {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	identity, registered := identityFrom(request.Context())
	for _, code := range observation.Signals {
		if agentmark.Dynamic(string(code)) {
			lib := value.library.state.Load()
			if !registered || lib == nil || !slices.Contains(lib.Known, string(code)) {
				api.Error(writer, 422, "invalid_indicator")
				return
			}
		}
	}
	if observation.WorkflowEntry != "" && !registered {
		api.Error(writer, http.StatusForbidden, "registered_evidence_required")
		return
	}
	if registered {
		if !identity.Owns(observation.SensorID, observation.Transport) {
			value.authFailed.Add(1)
			api.Error(writer, http.StatusForbidden, "node_identity_mismatch")
			return
		}
	} else {
		owned, err := value.Registry.SensorIsRegistered(request.Context(), observation.SensorID)
		if err != nil {
			receipt.storageError(err)
			value.storageError(writer, err)
			return
		}
		if owned {
			value.authFailed.Add(1)
			api.Error(writer, http.StatusForbidden, "node_identity_mismatch")
			return
		}
	}
	sourceRef := ""
	observedAt := 0.0
	if observation.Evidence != "" {
		if !registered || identity.EvidenceKey == "" {
			api.Error(writer, http.StatusBadRequest, "registered_evidence_required")
			return
		}
		// Authentication has already verified this request's node and unwrapped
		// its current key. Only queued samples from a rotation need the keyring.
		opened, err := evidence.Open(identity.EvidenceKey, observation.Evidence)
		if err != nil {
			opened, err = value.Registry.OpenEvidence(request.Context(), identity.ID, observation.Evidence)
		}
		if err != nil && !errors.Is(err, nodes.ErrInvalidEvidence) {
			receipt.storageError(err)
			value.storageError(writer, err)
			return
		}
		if err != nil || opened.EventID != observation.EventID || opened.SensorID != observation.SensorID || opened.Protocol != observation.Transport ||
			(observation.SimFlow != nil && !observation.SimFlow.MatchesEvidence(opened)) {
			api.Error(writer, http.StatusBadRequest, "invalid_evidence")
			return
		}
		sourceRef = privacy.Digest(value.Config.PrivacyKey, "source-v1:"+opened.PeerIP, 32)
		observedAt = opened.ObservedAt
		if observation.Transport == "ssh" && observation.Lifecycle == nil && observation.SimFlow == nil && (opened.Terminal != nil || opened.Summary == "SSH command") {
			observation.CommandRef = privacy.Digest(value.Config.PrivacyKey, "ssh-command-v1:"+opened.InputSHA256, 32)
		}
		if observation.Lifecycle != nil {
			fingerprint, err := observation.Lifecycle.Fingerprint()
			if err != nil || fingerprint != opened.InputSHA256 || opened.Terminal != nil {
				api.Error(writer, http.StatusBadRequest, "invalid_evidence")
				return
			}
		}
	}
	if (observation.Target == job.Receipt || job.Target(string(observation.Target)) || restore.IsTarget(string(observation.Target))) && (!registered || sourceRef == "") {
		api.Error(writer, http.StatusBadRequest, "registered_evidence_required")
		return
	}
	window := store.EvidenceAdmissionWindow{}
	if observedAt > 0 && value.Config.EvidenceAdmissionDays > 0 {
		now := time.Now()
		window = store.EvidenceAdmissionWindow{
			NotBefore: model.Epoch(now.Add(-time.Duration(value.Config.EvidenceAdmissionDays) * 24 * time.Hour)),
			NotAfter:  model.Epoch(now.Add(5 * time.Minute)),
		}
	}
	if observation.Lifecycle != nil {
		if !registered || sourceRef == "" {
			api.Error(writer, http.StatusBadRequest, "registered_evidence_required")
			return
		}
		replayed, err := value.Store.RecordSSHLifecycleDeliveryWithin(request.Context(), identity.ID, sourceRef, observation, observedAt,
			value.Config.SSHLifecycleMaxEvents, window, value.Config.SSHLifecycleMaxEventsPerNode)
		switch {
		case errors.Is(err, store.ErrSSHLifecycleCapacity):
			receipt.capacity = true
			value.lifecycleCapacity.Add(1)
			writer.Header().Set("Retry-After", "60")
			api.Error(writer, http.StatusServiceUnavailable, "capacity_reached")
		case errors.Is(err, store.ErrEvidenceAdmissionWindow):
			api.Error(writer, http.StatusConflict, "evidence_outside_admission_window")
		case errors.Is(err, store.ErrSSHLifecycleConflict):
			api.Error(writer, http.StatusConflict, "connection_conflict")
		case errors.Is(err, store.ErrWriteQueueFull):
			backpressured = true
			receipt.storageError(err)
			value.storageError(writer, err)
		case err != nil:
			receipt.storageError(err)
			value.storageError(writer, err)
		default:
			receipt.accept(replayed, observation.Lifecycle.Stage == "closed", observedAt)
			api.JSON(writer, http.StatusOK, model.Reply{Status: http.StatusOK, MediaType: "text/plain", Source: "rules"})
		}
		return
	}
	concurrent := value.flow.reading.Load() > 0
	late := observedAt > 0 && float64(started.UnixNano())/1e9-observedAt >= analytics.LateSeconds
	defer func() { value.flow.record(receipt, late, concurrent, time.Since(started)) }()
	selected := value.Engine
	if registered {
		selected = &engine.Engine{Store: value.Store, MaxEvents: value.Config.MaxEvents, NodeID: identity.ID, HandoffFailure: value.workflowHandoffFailure,
			Persona: persona.FromSeed(identity.PersonaSeed, value.Config.SSHPort, value.Config.HTTPPort).WithProject(value.ScenarioProject)}
	}
	reply, narrate, replayed, err := selected.InteractDeliveryWithin(request.Context(), observation, sourceRef, value.Config.LLMURL != "", observedAt, window)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrIngestQueueFull):
			backpressured = true
			receipt.storageError(err)
			writeIngestBackpressure(writer)
		case errors.Is(err, store.ErrWriteQueueFull):
			backpressured = true
			receipt.storageError(err)
			value.storageError(writer, err)
		case errors.Is(err, engine.ErrCapacity):
			receipt.capacity = true
			value.eventCapacity.Add(1)
			writer.Header().Set("Retry-After", "60")
			api.Error(writer, http.StatusServiceUnavailable, "capacity_reached")
		case errors.Is(err, store.ErrEvidenceAdmissionWindow):
			api.Error(writer, http.StatusConflict, "evidence_outside_admission_window")
		case errors.Is(err, engine.ErrConflict), errors.Is(err, engine.ErrDuplicateContent):
			api.Error(writer, http.StatusConflict, "session_conflict")
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			receipt.state = failedIngress
			api.Error(writer, http.StatusRequestTimeout, "request_timeout")
		default:
			receipt.storageError(err)
			value.storageError(writer, err)
		}
		return
	}
	receipt.accept(replayed, true, observedAt)
	if registered && !replayed {
		value.recordCorrelationBindings(observation)
	}
	if narrate {
		reply, err = value.resolveNarrative(request.Context(), observation.EventID.String(), observation.Transport, reply)
		if err != nil {
			receipt.storageError(err)
			if errors.Is(err, store.ErrIngestQueueFull) {
				backpressured = true
				writeIngestBackpressure(writer)
				return
			}
			if errors.Is(err, store.ErrWriteQueueFull) {
				backpressured = true
			}
			value.storageError(writer, err)
			return
		}
	}
	api.JSON(writer, http.StatusOK, reply)
}

// Queue pressure is a transient service failure distinct from persistent
// event capacity and replica refusals. The node retains its unconfirmed item.
func writeIngestBackpressure(writer http.ResponseWriter) {
	writer.Header().Set("Retry-After", "1")
	api.Error(writer, http.StatusServiceUnavailable, "ingest_queue_full")
}

func (value *Server) heartbeat(writer http.ResponseWriter, request *http.Request) {
	var input heartbeatInput
	if !api.DecodeJSON(writer, request, &input, api.MaxDocumentBody) {
		return
	}
	if !validSensorID(input.SensorID) || input.Pending < 0 || input.Pending > 200000 ||
		(input.Terminal != nil && !input.Terminal.valid()) ||
		(input.Queue != nil && !validQueueUsage(*input.Queue, input.Pending, time.Now())) ||
		(input.Workflow != nil && !validWorkflowCapabilities(input.SensorID, *input.Workflow)) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	identity, registered := identityFrom(request.Context())
	if registered {
		if !identity.Owns(input.SensorID, "") {
			value.authFailed.Add(1)
			api.Error(writer, http.StatusForbidden, "node_identity_mismatch")
			return
		}
	} else {
		owned, err := value.Registry.SensorIsRegistered(request.Context(), input.SensorID)
		if err != nil {
			value.storageError(writer, err)
			return
		}
		if owned {
			value.authFailed.Add(1)
			api.Error(writer, http.StatusForbidden, "node_identity_mismatch")
			return
		}
	}
	if (input.Workflow != nil || input.Queue != nil || input.Traffic != nil || input.AgentDead != nil || input.Protocols != nil || input.PolicyReceipt != nil) && !registered {
		api.Error(writer, http.StatusForbidden, "node_identity_mismatch")
		return
	}
	if input.Terminal != nil && (!registered || len(input.SensorID) < 4 || input.SensorID[len(input.SensorID)-4:] != "-ssh") {
		api.Error(writer, http.StatusForbidden, "node_identity_mismatch")
		return
	}
	role := strings.TrimPrefix(input.SensorID, identity.ID+"-")
	if input.LedgerScope != "" && (!registered || role != "http" || !validLedgerScope(input.LedgerScope)) {
		api.Error(writer, http.StatusUnprocessableEntity, "invalid_ledger_scope")
		return
	}
	if b := input.BusinessCommits; b != nil && (!registered || role != "http" || b.Generation != identity.Version || !b.Valid()) {
		api.Error(writer, http.StatusUnprocessableEntity, "invalid_business_commits")
		return
	}
	if input.Queue != nil && input.Queue.Admission != nil {
		a := input.Queue.Admission
		if !value.Config.PilotCounters || (role != "http" && role != "ssh") || a.TrackedSinceUS <= 0 || a.TrackedSinceUS > time.Now().Add(2*time.Minute).UnixMicro() || a.CapacityRefusals == nil || *a.CapacityRefusals < 0 || *a.CapacityRefusals > 1<<52 {
			api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
			return
		}
	}
	if input.AgentDead != nil && (role != "agent" || !input.AgentDead.Valid()) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	if input.Traffic != nil && (role != "http" && role != "ssh" || !input.Traffic.Valid(role)) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	if input.PolicyReceipt != nil && ((role != "http" && role != "ssh") || !input.PolicyReceipt.Valid()) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	if input.SwarmSlots != nil && (!registered || role != "http" || *input.SwarmSlots < 0 || *input.SwarmSlots > swarm.MaxServices) {
		api.Error(writer, http.StatusUnprocessableEntity, "invalid_swarm_capacity")
		return
	}
	if input.Swarm != nil && (!registered || role != "http" || !input.Swarm.Valid()) {
		api.Error(writer, http.StatusUnprocessableEntity, "invalid_swarm_report")
		return
	}
	var protocols *model.ProtocolHealth
	if input.Protocols != nil {
		var err error
		protocols, err = model.DecodeProtocolHealth(input.Protocols)
		if role != "http" || err != nil || !matchingProtocols(protocols, input.Traffic, input.Workflow) {
			api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
			return
		}
	}
	if err := value.Store.Heartbeat(request.Context(), input.SensorID, input.Pending); err != nil {
		value.storageError(writer, err)
		return
	}
	if input.Terminal != nil {
		value.terminalMu.Lock()
		value.terminals[input.SensorID] = terminalSample{seen: time.Now(), metrics: *input.Terminal}
		value.terminalMu.Unlock()
	}
	if registered {
		value.terminalMu.Lock()
		value.recordTopologySample(input.SensorID, identity.Version, input.Workflow, input.PolicyReceipt, time.Now())
		value.recordQueueUsage(input.SensorID, input.Queue, time.Now())
		value.recordListenerSample(input.SensorID, input.Traffic, time.Now())
		if role == "http" {
			value.recordProtocolSample(identity.ID, identity.Version, protocols, time.Now())
		}
		if role == "agent" {
			value.recordAgentDeadSample(identity.ID, identity.Version, input.AgentDead, time.Now())
		}
		if input.Workflow != nil {
			value.workflows[input.SensorID] = workflowSample{WorkflowCapabilities: *input.Workflow, Seen: time.Now()}
		} else {
			delete(value.workflows, input.SensorID)
		}
		value.terminalMu.Unlock()
	}
	if registered && role == "agent" {
		api.JSON(writer, http.StatusOK, map[string]any{"status": "ok", "agent_dead_version": 1})
		return
	}
	if registered && (role == "http" || role == "ssh") {
		ack := map[string]any{"status": "ok", "listener_traffic_version": 1, "policy_receipt_version": 1}
		if role == "http" {
			if lib := value.library.state.Load(); lib != nil {
				ack["indicators"] = lib.Current.Program
			}
			ack["protocol_health_version"] = 1
			ack["local_models_version"] = 1
			ack["swarm_slots_version"] = 1
			ack["ledger_scope_version"] = 1
			ack["business_commits_version"] = 1
			if b := input.BusinessCommits; b != nil {
				// Keep policy delivery live on receipt-store errors. The probe
				// retries its bounded batch until it gets an explicit ack.
				err := value.Store.ConfirmSceneCommits(request.Context(), value.Config.EnterpriseSite, identity.ID, identity.EvidenceKey, *b)
				if err == nil {
					ack["business_commits_ack"] = true
				} else {
					value.storageFailures.Add(1)
				}
			}
			value.swarm.observeLedgerScope(identity.ID, identity.Version, input.LedgerScope, time.Now())
			program := value.swarm.exchangeCapacity(identity.ID, identity.Version, input.Swarm, input.SwarmSlots)
			// The authenticated assignment remains authoritative. No scene may
			// publish a route, address an unassigned node or substitute a preview.
			if len(program.Services) > 0 {
				if scene, revision, err := value.distributedScene(request.Context()); err == nil {
					update := swarm.SceneUpdate{Revision: revision, Unix: time.Now().Unix()}
					if scene.Version != 0 {
						update.Active = &scene
					}
					if update.Valid() {
						program.Scene = &update
					}
				}
			}
			ack["swarm"] = program
		}
		if value.Config.PilotCounters {
			ack["pilot_counters_version"] = 1
		}
		api.JSON(writer, http.StatusOK, ack)
		return
	}
	api.JSON(writer, http.StatusOK, map[string]string{"status": "ok"})
}

func (value *Server) nodePolicy(writer http.ResponseWriter, request *http.Request) {
	nodeID := ""
	if identity, ok := identityFrom(request.Context()); ok {
		nodeID = identity.ID
	}
	policy, err := value.Store.Policy(request.Context(), nodeID)
	if err != nil {
		value.storageError(writer, err)
		return
	}
	api.JSON(writer, http.StatusOK, policy)
}

func (value *Server) directives(writer http.ResponseWriter, request *http.Request) {
	nodeID := ""
	if identity, ok := identityFrom(request.Context()); ok {
		nodeID = identity.ID
	}
	items, err := value.Investigation.Directives(request.Context(), nodeID)
	if err != nil {
		value.storageError(writer, err)
		return
	}
	api.JSON(writer, http.StatusOK, map[string]any{"items": items, "server_time": model.Epoch(time.Now())})
}

func validSensorID(raw string) bool {
	if len(raw) < 1 || len(raw) > 40 {
		return false
	}
	for _, r := range raw {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}
