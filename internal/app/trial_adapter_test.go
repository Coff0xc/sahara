package app

import (
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

func TestJournalSessionValidationRejectsSameCountWithDifferentHead(t *testing.T) {
	state := journalState{
		acceptedCount: 1, acceptedHead: strings.Repeat("a", 64),
		pending: map[string]trialprotocol.Event{},
	}
	session := trialprotocol.Session{
		AcceptedEvents: 1, ExpectedSequence: 2, HeadHash: strings.Repeat("a", 64),
	}
	if err := validateJournalAgainstSession(&state, session); err != nil {
		t.Fatalf("matching journal and session were rejected: %v", err)
	}
	session.HeadHash = strings.Repeat("b", 64)
	if err := validateJournalAgainstSession(&state, session); err == nil {
		t.Fatal("controller with the same event count but a different head was accepted")
	}
}

func TestJournalSessionValidationAcceptsOnlyRecordedPendingPrefix(t *testing.T) {
	first := strings.Repeat("1", 64)
	second := strings.Repeat("2", 64)
	state := journalState{
		acceptedCount: 1, acceptedHead: first,
		pendingOrder: []string{"second", "third"},
		pending: map[string]trialprotocol.Event{
			"second": {
				ID: "event-2", Sequence: 2, PreviousHash: first, Hash: second,
			},
			"third": {
				ID: "event-3", Sequence: 3, PreviousHash: second, Hash: strings.Repeat("3", 64),
			},
		},
	}
	session := trialprotocol.Session{
		AcceptedEvents: 2, ExpectedSequence: 3, HeadHash: second,
	}
	if err := validateJournalAgainstSession(&state, session); err != nil {
		t.Fatalf("recorded ambiguous acceptance was rejected: %v", err)
	}
	session.HeadHash = strings.Repeat("f", 64)
	if err := validateJournalAgainstSession(&state, session); err == nil {
		t.Fatal("controller head outside the recorded pending chain was accepted")
	}
}

func TestJournalAcceptanceBindsReceiptToNextSignedEvent(t *testing.T) {
	event := trialprotocol.Event{
		ID: "event-1", TrialID: "trial-1", Sequence: 1,
		PreviousHash: trialprotocol.ZeroHash, Hash: strings.Repeat("4", 64),
	}
	state := journalState{
		accepted: map[string]bool{}, pending: map[string]trialprotocol.Event{"observation-1": event},
		acceptedHead: trialprotocol.ZeroHash,
	}
	receipt := trialprotocol.Receipt{
		Protocol: trialprotocol.Protocol, TrialID: event.TrialID, EventID: event.ID,
		EventHash: event.Hash, Sequence: event.Sequence, ReceivedAt: time.Now().UTC(),
	}
	if err := validateAcceptance(&state, "observation-1", event, receipt); err != nil {
		t.Fatalf("matching journal acceptance was rejected: %v", err)
	}
	receipt.EventHash = strings.Repeat("5", 64)
	if err := validateAcceptance(&state, "observation-1", event, receipt); err == nil {
		t.Fatal("receipt for a different event was accepted into the journal")
	}
}
