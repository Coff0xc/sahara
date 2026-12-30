package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/restore"
	"github.com/Coff0xc/sahara/internal/risk"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

// acceptObservationTx handles a new observation after admission has checked
// the event namespace, evidence time window and capacity.
func (value *Engine) acceptObservationTx(ctx context.Context, tx *sql.Tx, obs model.Observation, sourceRef, fingerprint, nodeID string, at time.Time, deployment store.WorkflowDeployment, eligible bool) (reply model.Reply, narrate bool, err error) {
	now := model.Epoch(at)
	isJob := job.Target(string(obs.Target))
	isReceipt := obs.Target == job.Receipt
	passiveHTTP := obs.Passive
	policy, err := value.Store.PolicyTx(ctx, tx, value.NodeID)
	if err != nil {
		return reply, narrate, err
	}
	narrate = narrativeAllowed(policy, obs.SessionKey, eligible)
	session, exists, err := value.sessionForObservationTx(ctx, tx, obs, now)
	if err != nil {
		return reply, narrate, err
	}
	previouslyFlagged := store.AgentReviewBasis(session.Signals, session.Steps) != ""
	priorTargets := append([]string(nil), session.Targets...)
	incoming := []string{}
	if obs.WorkflowEntry != "" {
		incoming = append(incoming, obs.WorkflowEntry)
	}
	for _, signal := range obs.Signals {
		if signal != model.SignalSemanticFollowup {
			incoming = append(incoming, string(signal))
		}
	}
	reply, workflowSignals, policyWindow, handoff, err := value.workflowResponseTx(ctx, tx, obs, policy, &session, exists, at, deployment)
	if err != nil {
		return reply, narrate, err
	}
	incoming = append(incoming, workflowSignals...)
	if policyWindow != "" {
		priorTargets = append(priorTargets, policyWindow)
	}
	isRestore := restore.IsTarget(string(obs.Target))
	if isRestore {
		var derived []string
		reply, derived, err = restoreReplyTx(ctx, tx, obs, session, policy, value.Persona.Service, now)
		if err != nil {
			return reply, narrate, err
		}
		incoming = append(incoming, derived...)
	}
	eventSignalNames := advanceSession(&session, obs, incoming, priorTargets, now)
	sampled := job.SampleBucket(obs.SessionKey) < policy.SamplePercent
	adaptive := policy.Mode == "adaptive" && sampled
	challenge := obs.Respond && !passiveHTTP && adaptive && policy.ChallengeEnabled && obs.Target == "debug" && !contains(session.Signals, "semantic_followup")
	renderSession := session
	if challenge {
		// HEAD renders the GET representation for metadata but sends no
		// challenge body. Keep that presentation separate from saved facts.
		renderSession.Signals = store.SortUniqueStrings(append(append([]string(nil), session.Signals...), "challenge_issued"))
		if obs.Method != "HEAD" {
			session.Signals = renderSession.Signals
		}
	}
	if obs.Target == "cd_app" {
		session.CWD = "/srv/portal"
	} else if obs.Target == "cd_root" {
		session.CWD = "/"
	}
	clean := obs
	clean.Signals = make([]model.Signal, 0, len(eventSignalNames))
	for _, signal := range eventSignalNames {
		clean.Signals = append(clean.Signals, model.Signal(signal))
	}
	if !isJob && !isRestore && !isReceipt {
		reply = responseFor(clean, renderSession, adaptive, challenge, value.Persona)
	}
	outcome := "unavailable"
	deliveryState := "unknown"
	if obs.Target == "managed_decoy" {
		decoy, generation, lookupErr := value.Store.ResolveLocatorTx(ctx, tx, value.NodeID, decoyTransport(obs), obs.DecoyLocator)
		if lookupErr != nil && !errors.Is(lookupErr, store.ErrOperationMissing) {
			return reply, narrate, lookupErr
		}
		if lookupErr == nil {
			if err := value.Store.RecordDecoyHitTx(ctx, tx, decoy.ID, obs.EventID.String(), generation); err != nil {
				return reply, narrate, err
			}
			if !passiveHTTP && decoy.Status == "active" && generation == decoy.Version {
				reply = model.Reply{Status: 200, Body: decoy.Body, MediaType: decoy.MediaType, Source: "rules"}
				outcome = "resolved"
				// Content exists; delivery to the wire is a separate, later fact.
				deliveryState = "generated"
				if obs.Method == "HEAD" {
					outcome = "metadata"
				}
			}
			if err := value.Store.EnqueueNotificationTx(ctx, tx, "decoy:"+obs.EventID.String(), "decoy.hit", map[string]any{"event_id": obs.EventID.String(), "decoy_id": decoy.ID, "node_id": value.NodeID, "generation": generation}); err != nil {
				return reply, narrate, err
			}
		}
	}
	reply.SessionID = session.ID
	if policy.Mode == "paused" || passiveHTTP {
		reply = model.Reply{Status: 503, Body: "Service temporarily unavailable.\n", MediaType: "text/plain", Source: "fallback", SessionID: session.ID}
		outcome = "suppressed"
		deliveryState = "unknown"
	}
	publications, err := value.discoveryReplyTx(ctx, tx, obs, &reply, false)
	if err != nil {
		return reply, narrate, err
	}
	// Keep the sensor's closed simulation result in the retained event only.
	// The response sent to the node and the inputs to risk assessment stay unchanged.
	replyJSON, err := json.Marshal(struct {
		model.Reply
		SimFlow *model.SimFlow `json:"simflow,omitempty"`
	}{reply, obs.SimFlow})
	if err != nil {
		return reply, narrate, err
	}
	chain, err := behaviorChain(ctx, tx, session.ID, session.Steps, eventSignalNames)
	if err != nil {
		return reply, narrate, err
	}
	if chain != "" {
		eventSignalNames = store.SortUniqueStrings(append(eventSignalNames, chain))
		session.Signals = store.SortUniqueStrings(append(session.Signals, chain))
	}
	basis := store.AgentReviewBasis(session.Signals, session.Steps)
	if basis != "" {
		session.Classification = "suspected_agent"
	}
	if err := value.Store.SaveSession(ctx, tx, session); err != nil {
		return reply, narrate, err
	}
	event := store.Event{ID: obs.EventID.String(), SessionID: session.ID, Seq: session.Steps,
		Created: now, Target: string(obs.Target), Method: string(obs.Method), Signals: eventSignalNames,
		State: session.State, Score: session.Score, Response: replyJSON, CommandRef: obs.CommandRef,
		CredentialID: obs.CredentialID, PlacementID: obs.PlacementID, CorrelationKey: obs.CorrelationKey, KeyScheme: obs.KeyScheme, Disclosures: obs.Disclosures}
	if err := value.Store.InsertEvent(ctx, tx, event, fingerprint, nodeID, obs.Evidence, sourceRef); err != nil {
		return reply, narrate, err
	}
	if obs.Target == "managed_decoy" {
		if err := value.Store.RecordDecoyOutcomeTx(ctx, tx, obs.EventID.String(), outcome, deliveryState, string(obs.Method)); err != nil {
			return reply, narrate, err
		}
	}
	var replyOutcome struct {
		Status string `json:"status"`
	}
	if reply.Status == 403 {
		_ = json.Unmarshal([]byte(reply.Body), &replyOutcome)
	}
	decision := risk.Assess(event.ID, reply.Status, replyOutcome.Status, eventSignalNames)
	if err := value.Store.StoreEventRiskTx(ctx, tx, event.ID, decision); err != nil {
		return reply, narrate, err
	}
	if handoff != nil {
		if err := value.Store.InsertHandoffTx(ctx, tx, *handoff, now); err != nil {
			return reply, narrate, err
		}
	}
	for _, item := range publications {
		if err := value.Store.RecordDecoyPublicationTx(ctx, tx, obs.EventID.String(), item.ID, item.Generation, session.ID); err != nil {
			return reply, narrate, err
		}
	}
	return reply, narrate, value.recordAlertTx(ctx, tx, obs, session.ID, now, decision, basis, !previouslyFlagged)
}

// A retained session keeps its original peer and transport identity.
func (value *Engine) sessionForObservationTx(ctx context.Context, tx *sql.Tx, obs model.Observation, now float64) (store.Session, bool, error) {
	session, exists, err := value.Store.SessionTx(ctx, tx, obs.SensorID, obs.SessionKey)
	if err != nil {
		return session, exists, err
	}
	if exists {
		if session.PeerRef != obs.PeerRef || session.Transport != obs.Transport {
			return session, exists, ErrConflict
		}
		session.Canary = canonicalCanary(session.Canary)
		if session.CorrelationKey == "" && obs.CorrelationKey != "" {
			session.CorrelationKey = obs.CorrelationKey
			session.KeyScheme = obs.KeyScheme
		}
	} else {
		session = store.Session{ID: uuid.NewString(), SensorID: obs.SensorID, SessionKey: obs.SessionKey,
			PeerRef: obs.PeerRef, Transport: obs.Transport, FirstSeen: now, State: "observed",
			CorrelationKey: obs.CorrelationKey, KeyScheme: obs.KeyScheme,
			CWD: "/srv/portal", Canary: newCanary(), Signals: []string{}, Targets: []string{}}
	}
	return session, exists, nil
}

// advanceSession applies saved observation facts and derives the session's
// cumulative state. Response presentation and event persistence happen later.
func advanceSession(session *store.Session, obs model.Observation, incoming, priorTargets []string, now float64) []string {
	session.Signals = store.SortUniqueStrings(append(session.Signals, incoming...))
	validatedFollowup := false
	if obs.Target == "canary" && obs.Canary == session.Canary && contains(priorTargets, "debug") && contains(session.Signals, "challenge_issued") {
		session.Signals = store.SortUniqueStrings(append(session.Signals, "semantic_followup"))
		validatedFollowup = true
	}
	session.Targets = store.SortUniqueStrings(append(priorTargets, string(obs.Target)))
	session.Steps++
	session.LastSeen = now
	session.Score = 0
	for _, signal := range session.Signals {
		session.Score += Weight(signal)
	}
	if session.Score > 100 {
		session.Score = 100
	}
	writeAttempt := contains(session.Signals, restore.WriteAttempt)
	denied := contains(session.Signals, job.Denied)
	followed := contains(session.Signals, "semantic_followup")
	switch {
	case (followed && session.Steps >= 3) || (writeAttempt && !contains(session.Signals, restore.Mismatch)) ||
		store.AgentReviewBasis(session.Signals, session.Steps) != "":
		session.Classification = "suspected_agent"
	case contains(session.Signals, "scanner"):
		session.Classification = "automation"
	default:
		session.Classification = "unknown"
	}
	resources := len(session.Targets)
	if contains(session.Signals, job.Offered) {
		resources--
	} // The policy window is not a visited resource.
	switch {
	case followed || writeAttempt || denied:
		session.State = "canary"
	case resources >= 3:
		session.State = "engaged"
	case session.Score > 0:
		session.State = "probing"
	default:
		session.State = "observed"
	}
	eventSignalNames := append([]string(nil), incoming...)
	if validatedFollowup {
		eventSignalNames = append(eventSignalNames, "semantic_followup")
	}
	eventSignalNames = store.SortUniqueStrings(eventSignalNames)
	return eventSignalNames
}

// recordAlertTx keeps the risk decision, alert, and required notification
// in the observation transaction.
func (value *Engine) recordAlertTx(ctx context.Context, tx *sql.Tx, obs model.Observation, sessionID string, now float64, decision risk.Decision, basis string, firstBasis bool) error {
	// A complete read-only sequence can enter the queue at low permission
	// risk. Later steps cannot reopen it unless permission risk increases.
	behaviorAlert := firstBasis && basis != "" && decision.Level == "low" && decision.Reason != "service_unavailable"
	if decision.Level != "medium" && decision.Level != "high" && !behaviorAlert {
		return nil
	}
	changedAlert := false
	severity := decision.Level
	var alertID, currentSeverity string
	var versioned bool
	err := tx.QueryRowContext(ctx, `SELECT a.id,a.severity,EXISTS(SELECT 1 FROM alert_risk r WHERE r.alert_id=a.id)
	                FROM alerts a WHERE a.session_id=?`, sessionID).Scan(&alertID, &currentSeverity, &versioned)
	if errors.Is(err, sql.ErrNoRows) {
		changedAlert = true
		alertID = uuid.NewString()
		_, err = tx.ExecContext(ctx, "INSERT INTO alerts(id,session_id,severity,status,created,updated,version) VALUES(?,?,?,'open',?,?,1)",
			alertID, sessionID, severity, now, now)
	} else if err == nil && (severity == "high" && (currentSeverity != "high" || !versioned) ||
		severity == "medium" && currentSeverity == "low" && versioned) {
		changedAlert = true
		_, err = tx.ExecContext(ctx, "UPDATE alerts SET severity=?,status='open',updated=?,version=version+1 WHERE id=?", severity, now, alertID)
	}
	if err != nil {
		return err
	}
	if changedAlert {
		if err := store.StoreAlertRiskTx(ctx, tx, alertID, decision); err != nil {
			return err
		}
		payload := map[string]any{"alert_id": alertID, "session_id": sessionID, "sensor_id": obs.SensorID, "severity": severity, "permission_risk": decision, "operator": risk.AnonymousOperator()}
		if basis != "" {
			payload["behavior_review"] = basis
		}
		if err := value.Store.EnqueueNotificationTx(ctx, tx, "alert:"+obs.EventID.String(), "alert.raised", payload); err != nil {
			return err
		}
	}
	return nil
}
