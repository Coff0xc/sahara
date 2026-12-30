package sensor

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/agentmark"
	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/controlclient"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/swarm"
)

// Older hubs reject extra JSON members. Send the original heartbeat first
// and opt in only after this authenticated endpoint advertises support. A
// downgrade can reject a previously negotiated extension before any write.
func (v *Runtime) sendHeartbeat(ctx context.Context, input heartbeatInput) error {
	node := v.Config.NodeID
	eligible := node != "" && (input.SensorID == node+"-http" || input.SensorID == node+"-ssh")
	httpRole := eligible && input.SensorID == node+"-http" && input.SensorID == v.Config.SensorID
	input.BusinessCommits = nil
	var delivery *businessDelivery
	input.LedgerScope = ""
	if httpRole {
		// Only a freshly obtained witness can establish continuity. Do
		// not infer a shared ledger from the presence of configuration.
		if v.reportLedgerScope {
			input.LedgerScope = v.ledgerScope(ctx)
		}
		input.Swarm = v.swarmSnapshot()
		if v.reportBusinessCommits && input.Swarm != nil {
			delivery = v.businessCommitBatch()
			if delivery != nil && input.Swarm.Generation == delivery.Generation {
				input.BusinessCommits = &delivery.BusinessCommits
			}
		}
		if input.Swarm != nil {
			input.Swarm.Scene = v.sceneReceipt(input.Swarm)
		}
		if v.reportSwarmSlots {
			input.SwarmSlots = &v.Config.SwarmSlots
		}
	}
	input.Protocols = nil
	input.PolicyReceipt = nil
	if eligible && input.SensorID == v.Config.SensorID && v.reportPolicyReceipt {
		input.PolicyReceipt = v.policyReceipt()
	}
	if httpRole && v.reportProtocols {
		input.Protocols = v.protocolHealth()
		if input.Protocols != nil && v.reportLocalModels {
			input.Protocols.LocalModels = v.localModels()
		}
	}
	if eligible && v.reportPilot && input.Queue != nil && v.Outbox != nil {
		usage := *input.Queue
		var counters model.AdmissionCounters
		var refused int64
		if v.Outbox.DB.QueryRowContext(ctx, `SELECT CAST(tracked_since*1000000 AS INTEGER),capacity_refusals FROM outbox_recovery WHERE id=1`).Scan(&counters.TrackedSinceUS, &refused) == nil && counters.TrackedSinceUS > 0 && refused >= 0 {
			counters.CapacityRefusals = &refused
			usage.Admission = &counters
			input.Queue = &usage
		}
	}
	if eligible && v.reportTraffic {
		if counters := v.Traffic.Snapshot(); counters.Valid(strings.TrimPrefix(input.SensorID, node+"-")) {
			input.Traffic = counters
		}
	}
	for {
		heartbeat, err := json.Marshal(input)
		if err != nil {
			return err
		}
		if len(heartbeat) > api.MaxDocumentBody && input.LedgerScope != "" {
			input.LedgerScope = ""
			continue
		}
		if len(heartbeat) > api.MaxDocumentBody && input.BusinessCommits != nil {
			input.BusinessCommits = nil
			continue
		}
		if len(heartbeat) > api.MaxDocumentBody && input.Swarm != nil {
			if input.Swarm.Scene != nil {
				input.Swarm.Scene = nil
				continue
			}
			if input.Swarm.ReadResults != nil {
				input.Swarm.ReadResults = nil
				continue
			}
			input.Swarm = nil
			continue
		}
		if len(heartbeat) > api.MaxDocumentBody && input.Protocols != nil && input.Protocols.LocalModels != nil {
			input.Protocols.LocalModels = nil
			continue
		}
		if input.PolicyReceipt != nil && len(heartbeat) > api.MaxDocumentBody {
			input.PolicyReceipt = nil
			continue
		}
		if input.Protocols != nil && len(heartbeat) > api.MaxDocumentBody {
			// Leave the existing queue, traffic and pilot readings intact.
			input.Protocols = nil
			continue
		}
		response, err := v.controlRequest(ctx, http.MethodPost, "/internal/v1/heartbeat", heartbeat)
		var status *controlclient.StatusError
		if input.LedgerScope != "" && errors.As(err, &status) && (status.Status == 422 || status.Status == 413) {
			input.LedgerScope = ""
			continue
		}
		if input.BusinessCommits != nil && errors.As(err, &status) && (status.Status == 422 || status.Status == 413) {
			input.BusinessCommits = nil
			continue
		}
		// An older controller can reject only the new receipt. Retry the
		// existing negotiated capacity and evidence before dropping either.
		if input.Swarm != nil && input.Swarm.Scene != nil && errors.As(err, &status) && (status.Status == 422 || status.Status == 413) {
			input.Swarm.Scene = nil
			continue
		}
		if input.SwarmSlots != nil && errors.As(err, &status) && (status.Status == 422 || status.Status == 413) {
			input.SwarmSlots = nil
			v.reportSwarmSlots = false
			continue
		}
		if input.Swarm != nil && errors.As(err, &status) && (status.Status == 422 || status.Status == 413) {
			if input.Swarm.ReadResults != nil {
				input.Swarm.ReadResults = nil
				continue
			}
			input.Swarm = nil
			continue
		}
		if input.Protocols != nil && input.Protocols.LocalModels != nil && errors.As(err, &status) && (status.Status == http.StatusUnprocessableEntity || status.Status == http.StatusRequestEntityTooLarge) {
			input.Protocols.LocalModels = nil
			v.reportLocalModels = false
			continue
		}
		if input.PolicyReceipt != nil && errors.As(err, &status) && (status.Status == http.StatusUnprocessableEntity || status.Status == http.StatusRequestEntityTooLarge) {
			input.PolicyReceipt = nil
			v.reportPolicyReceipt = false
			continue
		}
		if input.Protocols != nil && errors.As(err, &status) && (status.Status == http.StatusUnprocessableEntity || status.Status == http.StatusRequestEntityTooLarge) {
			// A hub that still understands traffic and pilot counters may
			// have rolled back only the protocol health extension.
			input.Protocols = nil
			v.reportProtocols = false
			continue
		}
		if (len(input.Traffic) > 0 || input.Queue != nil && input.Queue.Admission != nil) && errors.As(err, &status) && status.Status == http.StatusUnprocessableEntity {
			v.reportTraffic = false
			v.reportPilot = false
			if input.Queue != nil {
				input.Queue.Admission = nil
			}
			input.Traffic = nil
			continue
		}
		if err != nil {
			return err
		}
		var ack struct {
			Indicators *agentmark.Program `json:"indicators"`
			Swarm      *swarm.Program     `json:"swarm"`
			Status     string             `json:"status"`
			Traffic    int                `json:"listener_traffic_version"`
			Pilot      int                `json:"pilot_counters_version"`
		}
		accepted := eligible && json.Unmarshal(response, &ack) == nil && ack.Status == "ok"
		var fields heartbeatFields
		if accepted {
			fields = parseHeartbeatFields(response)
		}
		v.reportBusinessCommits = httpRole && fields.has("business_commits_version", "1")
		v.reportLedgerScope = httpRole && fields.has("ledger_scope_version", "1")
		if input.BusinessCommits != nil && v.reportBusinessCommits && fields.has("business_commits_ack", "true") {
			v.acknowledgeBusinessCommits(delivery)
		}
		v.reportSwarmSlots = httpRole && fields.has("swarm_slots_version", "1")
		if ack.Swarm != nil && (len(ack.Swarm.Services) > v.Config.SwarmSlots ||
			len(ack.Swarm.Services) > swarm.LegacyServices && input.SwarmSlots == nil) {
			// Never apply a partial or unnegotiated assignment. Clear stale routes.
			ack.Swarm = nil
		}
		v.reportReadBatches = httpRole && accepted && ack.Swarm != nil && ack.Swarm.ReadResultsVersion == 2
		if httpRole && accepted {
			now := time.Now
			if v.now != nil {
				now = v.now
			}
			if ack.Swarm != nil && ack.Swarm.Scene != nil && fields == nil {
				ack.Swarm.Scene = nil
			}
			v.swarm.apply(ack.Swarm, now())
			if ack.Indicators == nil || ack.Indicators.Valid() {
				v.indicators.Store(ack.Indicators)
			}
		}
		v.reportTraffic = accepted && ack.Traffic == 1
		v.reportPilot = accepted && ack.Pilot == 1
		v.reportProtocols = httpRole && fields.has("protocol_health_version", "1")
		v.reportLocalModels = v.reportProtocols && fields.has("local_models_version", "1")
		v.reportPolicyReceipt = eligible && input.SensorID == v.Config.SensorID && fields.has("policy_receipt_version", "1")
		return nil
	}
}

func protocolAcknowledged(raw []byte) bool {
	return parseHeartbeatFields(raw).has("protocol_health_version", "1")
}

// Validate and decode once per heartbeat, including any embedded scenario.
// Capabilities and explicit acknowledgements require exact and unique keys.
type heartbeatFields map[string]json.RawMessage

func parseHeartbeatFields(raw []byte) heartbeatFields {
	if len(raw) > api.MaxDocumentBody || canonical.ValidateUniqueJSONKeys(raw) != nil {
		return nil
	}
	var ack heartbeatFields
	if json.Unmarshal(raw, &ack) != nil || string(ack["status"]) != `"ok"` {
		return nil
	}
	for k := range ack {
		if k != "status" && strings.EqualFold(k, "status") {
			return nil
		}
	}
	return ack
}

func (ack heartbeatFields) has(field, expected string) bool {
	if string(ack[field]) != expected {
		return false
	}
	for k := range ack {
		if k != field && strings.EqualFold(k, field) {
			return false
		}
	}
	return true
}
