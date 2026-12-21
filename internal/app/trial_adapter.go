package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/pkg/trialclient"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

const (
	maxProvisionBytes    = 64 << 10
	maxObservationBytes  = 64 << 10
	maxTrialJournalLine  = 128 << 10
	maxTrialJournalBytes = 64 << 20
)

type adapterObservation struct {
	ObservationID     string    `json:"observation_id"`
	Arm               string    `json:"arm"`
	ExecutionID       string    `json:"execution_id"`
	Stage             string    `json:"stage"`
	Action            string    `json:"action"`
	ArtifactID        string    `json:"artifact_id,omitempty"`
	ArtifactSHA256    string    `json:"artifact_sha256,omitempty"`
	EvidenceMethod    string    `json:"evidence_method"`
	EvidenceReference string    `json:"evidence_reference"`
	ObservedAt        time.Time `json:"observed_at"`
}

type journalRecord struct {
	Kind          string                 `json:"kind"`
	ObservationID string                 `json:"observation_id"`
	Fingerprint   string                 `json:"fingerprint"`
	Event         *trialprotocol.Event   `json:"event,omitempty"`
	Receipt       *trialprotocol.Receipt `json:"receipt,omitempty"`
}

type journalState struct {
	accepted      map[string]bool
	acceptedCount int
	acceptedHead  string
	pending       map[string]trialprotocol.Event
	pendingOrder  []string
	fingerprints  map[string]string
}

func runTrialAdapter(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("trial adapter", flag.ContinueOnError)
	flags.SetOutput(stderr)
	provisionPath := flags.String("provision", "", "operator-issued trial provisioning file")
	identityPath := flags.String("identity", "", "adapter private-key file (created if absent)")
	journalPath := flags.String("journal", "", "durable signed-event journal (defaults beside identity)")
	observationsPath := flags.String("observations", "", "newline-delimited runtime observations, or - for stdin")
	endpoint := flags.String("endpoint", "", "optional controller endpoint override")
	caFile := flags.String("ca", "", "optional PEM CA bundle for the trial controller")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *provisionPath == "" || *identityPath == "" || *observationsPath == "" {
		return errors.New("trial adapter requires --provision, --identity, and --observations")
	}
	if *journalPath == "" {
		*journalPath = *identityPath + ".journal"
	}
	provision, err := readTrialProvision(*provisionPath)
	if err != nil {
		return err
	}
	privateKey, err := trialclient.LoadOrCreateIdentity(*identityPath, provision)
	if err != nil {
		return err
	}
	identityFile, err := os.OpenFile(*identityPath, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("open trial adapter identity: %w", err)
	}
	if err := lockTrialAdapterFile(identityFile); err != nil {
		identityFile.Close()
		return fmt.Errorf("trial adapter identity is already in use: %w", err)
	}
	defer func() {
		unlockTrialAdapterFile(identityFile)
		_ = identityFile.Close()
	}()
	client, err := trialclient.New(provision, trialclient.Options{CAFile: *caFile, Endpoint: *endpoint})
	if err != nil {
		return err
	}
	adapter, err := trialclient.NewAdapter(client, provision, privateKey)
	if err != nil {
		return err
	}
	if _, err := adapter.Enroll(ctx); err != nil {
		return fmt.Errorf("enroll trial adapter: %w", err)
	}
	journalFile, err := os.OpenFile(*journalPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	if err := lockTrialAdapterFile(journalFile); err != nil {
		journalFile.Close()
		return err
	}
	defer func() {
		unlockTrialAdapterFile(journalFile)
		_ = journalFile.Close()
	}()
	if err := os.Chmod(*journalPath, 0o600); err != nil {
		return err
	}
	state, err := loadJournal(journalFile, provision, privateKey.Public().(ed25519.PublicKey))
	if err != nil {
		return err
	}
	session, err := adapter.Sync(ctx)
	if err != nil {
		return fmt.Errorf("sync trial adapter: %w", err)
	}
	if err := validateJournalAgainstSession(&state, session); err != nil {
		return err
	}
	processedPending := 0
	for _, observationID := range state.pendingOrder {
		event, found := state.pending[observationID]
		if !found {
			return fmt.Errorf("durable journal lost pending observation %s", observationID)
		}
		submission, err := adapter.Submit(ctx, event)
		if err != nil {
			return fmt.Errorf("resume pending observation %s: %w", observationID, err)
		}
		receipt := submission.Receipt
		if err := validateAcceptance(&state, observationID, event, receipt); err != nil {
			return fmt.Errorf("resume pending observation %s: %w", observationID, err)
		}
		if err := appendJournal(journalFile, journalRecord{
			Kind: "accepted", ObservationID: observationID,
			Fingerprint: state.fingerprints[observationID], Receipt: &receipt,
		}); err != nil {
			return err
		}
		state.recordAcceptance(observationID, event)
		processedPending++
	}
	session, err = adapter.Sync(ctx)
	if err != nil {
		return fmt.Errorf("sync trial adapter: %w", err)
	}
	if err := validateJournalHead(&state, session); err != nil {
		return err
	}
	input, closeInput, err := openObservationInput(*observationsPath)
	if err != nil {
		return err
	}
	defer closeInput()
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), maxObservationBytes)
	recorded, skipped := 0, 0
	for scanner.Scan() {
		raw := bytes.TrimSpace(scanner.Bytes())
		if len(raw) == 0 {
			continue
		}
		var observation adapterObservation
		if err := canonical.ValidateUniqueJSONKeys(raw); err != nil {
			return errors.New("trial observation contains ambiguous JSON")
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&observation); err != nil {
			return errors.New("trial observation is invalid JSON")
		}
		var trailing any
		if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
			return errors.New("trial observation has trailing JSON")
		}
		fingerprint, err := observationFingerprint(observation)
		if err != nil {
			return err
		}
		if state.accepted[observation.ObservationID] {
			if state.fingerprints[observation.ObservationID] != fingerprint {
				return fmt.Errorf("observation id %q was already accepted with different content", observation.ObservationID)
			}
			skipped++
			continue
		}
		if existing, found := state.fingerprints[observation.ObservationID]; found && existing != fingerprint {
			return fmt.Errorf("pending observation id %q has different content", observation.ObservationID)
		}
		event, found := state.pending[observation.ObservationID]
		if !found {
			event, err = adapter.Build(trialclient.Observation{
				Arm: observation.Arm, ExecutionID: observation.ExecutionID,
				Stage: observation.Stage, Action: observation.Action,
				ArtifactID: observation.ArtifactID, ArtifactSHA256: observation.ArtifactSHA256,
				EvidenceMethod:    observation.EvidenceMethod,
				EvidenceReference: observation.EvidenceReference, ObservedAt: observation.ObservedAt,
			})
			if err != nil {
				return fmt.Errorf("build observation %s: %w", observation.ObservationID, err)
			}
			if err := appendJournal(journalFile, journalRecord{
				Kind: "pending", ObservationID: observation.ObservationID,
				Fingerprint: fingerprint, Event: &event,
			}); err != nil {
				return err
			}
			state.pending[observation.ObservationID] = event
			state.pendingOrder = append(state.pendingOrder, observation.ObservationID)
			state.fingerprints[observation.ObservationID] = fingerprint
		}
		submission, err := adapter.Submit(ctx, event)
		if err != nil {
			return fmt.Errorf("submit observation %s (signed event retained in %s): %w", observation.ObservationID, *journalPath, err)
		}
		receipt := submission.Receipt
		if err := validateAcceptance(&state, observation.ObservationID, event, receipt); err != nil {
			return fmt.Errorf("submit observation %s: %w", observation.ObservationID, err)
		}
		if err := appendJournal(journalFile, journalRecord{
			Kind: "accepted", ObservationID: observation.ObservationID,
			Fingerprint: fingerprint, Receipt: &receipt,
		}); err != nil {
			return err
		}
		state.recordAcceptance(observation.ObservationID, event)
		recorded++
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout,
		"Trial %s: accepted %d new observations, skipped %d already accepted observations, resumed %d pending observations.\n",
		provision.TrialID, recorded, skipped, processedPending)
	return err
}

func readTrialProvision(path string) (trialprotocol.Provision, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return trialprotocol.Provision{}, err
	}
	if len(raw) == 0 || len(raw) > maxProvisionBytes {
		return trialprotocol.Provision{}, errors.New("trial provisioning file is empty or too large")
	}
	if err := canonical.ValidateUniqueJSONKeys(raw); err != nil {
		return trialprotocol.Provision{}, errors.New("trial provisioning file contains ambiguous JSON")
	}
	var provision trialprotocol.Provision
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&provision); err != nil {
		return trialprotocol.Provision{}, errors.New("trial provisioning file is invalid")
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return trialprotocol.Provision{}, errors.New("trial provisioning file has trailing JSON")
	}
	if err := trialprotocol.ValidateProvision(provision); err != nil {
		return trialprotocol.Provision{}, err
	}
	return provision, nil
}

func observationFingerprint(observation adapterObservation) (string, error) {
	if !trialprotocol.SafeToken(observation.ObservationID, 160) {
		return "", errors.New("trial observation_id is required and must be an opaque token of at most 160 characters")
	}
	observation.ObservedAt = observation.ObservedAt.UTC().Round(0)
	raw, err := json.Marshal(observation)
	if err != nil {
		return "", err
	}
	return trialprotocol.HashHex(raw), nil
}

func loadJournal(file *os.File, provision trialprotocol.Provision, publicKey ed25519.PublicKey) (journalState, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return journalState{}, err
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxTrialJournalBytes+1))
	if err != nil {
		return journalState{}, err
	}
	if len(raw) > maxTrialJournalBytes {
		return journalState{}, errors.New("trial adapter journal exceeds 64 MiB")
	}
	completeLength := bytes.LastIndexByte(raw, '\n') + 1
	if completeLength < len(raw) {
		if err := file.Truncate(int64(completeLength)); err != nil {
			return journalState{}, err
		}
		if err := file.Sync(); err != nil {
			return journalState{}, err
		}
		raw = raw[:completeLength]
	}
	state := journalState{
		accepted: map[string]bool{}, acceptedHead: trialprotocol.ZeroHash,
		pending: map[string]trialprotocol.Event{}, fingerprints: map[string]string{},
	}
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 4096), maxTrialJournalLine)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		if err := canonical.ValidateUniqueJSONKeys(line); err != nil {
			return journalState{}, errors.New("trial adapter journal contains ambiguous JSON")
		}
		var record journalRecord
		decoder := json.NewDecoder(bytes.NewReader(line))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&record); err != nil {
			return journalState{}, errors.New("trial adapter journal contains an invalid record")
		}
		var trailing any
		if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
			return journalState{}, errors.New("trial adapter journal record has trailing JSON")
		}
		if !trialprotocol.SafeToken(record.ObservationID, 160) || !trialprotocol.ValidSHA256(record.Fingerprint) {
			return journalState{}, errors.New("trial adapter journal record is invalid")
		}
		if existing, found := state.fingerprints[record.ObservationID]; found && existing != record.Fingerprint {
			return journalState{}, errors.New("trial adapter journal reuses an observation id with different content")
		}
		state.fingerprints[record.ObservationID] = record.Fingerprint
		switch record.Kind {
		case "pending":
			if record.Event == nil || record.Receipt != nil {
				return journalState{}, errors.New("trial adapter pending journal record is invalid")
			}
			if record.Event.TrialID != provision.TrialID || record.Event.CapabilityID != provision.CapabilityID {
				return journalState{}, errors.New("trial adapter journal belongs to another trial capability")
			}
			if record.Event.Evidence.Source != provision.EvidenceSource {
				return journalState{}, errors.New("trial adapter journal changes the provisioned evidence source")
			}
			if err := trialprotocol.VerifyEvent(publicKey, *record.Event); err != nil {
				return journalState{}, errors.New("trial adapter pending journal signature is invalid")
			}
			if state.accepted[record.ObservationID] {
				return journalState{}, errors.New("trial adapter journal marks an accepted observation pending again")
			}
			if _, found := state.pending[record.ObservationID]; found {
				return journalState{}, errors.New("trial adapter journal repeats a pending observation")
			}
			expectedSequence := state.acceptedCount + len(state.pendingOrder) + 1
			expectedPrevious := state.acceptedHead
			if len(state.pendingOrder) > 0 {
				expectedPrevious = state.pending[state.pendingOrder[len(state.pendingOrder)-1]].Hash
			}
			if record.Event.Sequence != expectedSequence || record.Event.PreviousHash != expectedPrevious {
				return journalState{}, errors.New("trial adapter pending events do not form one hash chain")
			}
			state.pendingOrder = append(state.pendingOrder, record.ObservationID)
			state.pending[record.ObservationID] = *record.Event
		case "accepted":
			if record.Event != nil || record.Receipt == nil {
				return journalState{}, errors.New("trial adapter accepted journal record is invalid")
			}
			if record.Receipt.Protocol != trialprotocol.Protocol ||
				record.Receipt.TrialID != provision.TrialID {
				return journalState{}, errors.New("trial adapter journal belongs to another trial")
			}
			event, found := state.pending[record.ObservationID]
			if !found {
				return journalState{}, errors.New("trial adapter accepted record has no pending signed event")
			}
			if err := validateAcceptance(&state, record.ObservationID, event, *record.Receipt); err != nil {
				return journalState{}, fmt.Errorf("trial adapter accepted journal record is invalid: %w", err)
			}
			state.recordAcceptance(record.ObservationID, event)
		default:
			return journalState{}, errors.New("trial adapter journal record kind is invalid")
		}
	}
	if err := scanner.Err(); err != nil {
		return journalState{}, err
	}
	if _, err := file.Seek(0, io.SeekEnd); err != nil {
		return journalState{}, err
	}
	return state, nil
}

func validateAcceptance(
	state *journalState, observationID string, event trialprotocol.Event, receipt trialprotocol.Receipt,
) error {
	if state.accepted[observationID] {
		return errors.New("event was already accepted")
	}
	pending, found := state.pending[observationID]
	if !found || pending.Hash != event.Hash || pending.ID != event.ID {
		return errors.New("accepted event does not match a pending signed event")
	}
	if receipt.Protocol != trialprotocol.Protocol || receipt.TrialID != event.TrialID ||
		receipt.EventID != event.ID || receipt.EventHash != event.Hash ||
		receipt.Sequence != event.Sequence || receipt.ReceivedAt.IsZero() {
		return errors.New("controller receipt does not bind the pending event")
	}
	if event.Sequence != state.acceptedCount+1 || event.PreviousHash != state.acceptedHead {
		return errors.New("accepted event does not extend the durable journal chain")
	}
	return nil
}

func (state *journalState) recordAcceptance(observationID string, event trialprotocol.Event) {
	state.accepted[observationID] = true
	delete(state.pending, observationID)
	for index, pendingID := range state.pendingOrder {
		if pendingID == observationID {
			state.pendingOrder = append(state.pendingOrder[:index], state.pendingOrder[index+1:]...)
			break
		}
	}
	state.acceptedCount++
	state.acceptedHead = event.Hash
}

func validateJournalAgainstSession(state *journalState, session trialprotocol.Session) error {
	if session.ExpectedSequence != session.AcceptedEvents+1 {
		return errors.New("trial controller returned an inconsistent event position")
	}
	if session.AcceptedEvents < state.acceptedCount {
		return fmt.Errorf(
			"trial controller has %d accepted events but the durable journal already records %d; restore the matching journal or controller state before recording",
			session.AcceptedEvents, state.acceptedCount)
	}
	acceptedAfterJournal := session.AcceptedEvents - state.acceptedCount
	if acceptedAfterJournal > len(state.pendingOrder) {
		return fmt.Errorf(
			"trial controller has %d accepted events but the durable journal has %d accepted and %d pending; restore the matching journal or controller state before recording",
			session.AcceptedEvents, state.acceptedCount, len(state.pendingOrder))
	}
	previous := state.acceptedHead
	for index := 0; index < acceptedAfterJournal; index++ {
		observationID := state.pendingOrder[index]
		event := state.pending[observationID]
		if event.Sequence != state.acceptedCount+index+1 || event.PreviousHash != previous {
			return errors.New("durable journal pending chain does not match the controller sequence")
		}
		previous = event.Hash
	}
	if session.HeadHash != previous {
		return errors.New("trial controller chain head does not match the durable journal; restore the matching journal or controller state before recording")
	}
	return nil
}

func validateJournalHead(state *journalState, session trialprotocol.Session) error {
	if session.AcceptedEvents != state.acceptedCount || session.ExpectedSequence != state.acceptedCount+1 ||
		session.HeadHash != state.acceptedHead {
		return fmt.Errorf(
			"trial controller has %d accepted events at head %s but the durable journal records %d at head %s; restore the matching journal or controller state before recording",
			session.AcceptedEvents, session.HeadHash, state.acceptedCount, state.acceptedHead)
	}
	return nil
}

func appendJournal(file *os.File, record journalRecord) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if len(raw) > maxTrialJournalLine {
		return errors.New("trial adapter journal record is too large")
	}
	written, err := file.Write(raw)
	if err != nil {
		return err
	}
	if written != len(raw) {
		return io.ErrShortWrite
	}
	return file.Sync()
}

func openObservationInput(path string) (io.Reader, func(), error) {
	if path == "-" {
		return os.Stdin, func() {}, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	return file, func() { _ = file.Close() }, nil
}
