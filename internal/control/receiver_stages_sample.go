package control

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

func stageFixture(name string, asOf int64, n int, issues bool) []stageExtract {
	hash := func(kind string, i int) string {
		return trialprotocol.HashHex([]byte(fmt.Sprintf("synthetic/%s/%s/%d", name, kind, i)))
	}
	var parts []stageExtract
	for _, role := range stageRoles {
		parts = append(parts, stageExtract{role, hash("receiver", 0), hash("scope", 0), asOf, []stageEvidence{}})
	}
	record := func(index int, r stageEvidence) { parts[index].Records = append(parts[index].Records, r) }
	for i := 1; i <= n+1; i++ {
		sent := asOf - 7200000 + int64(10*i)
		if i == n+1 {
			sent = asOf - 1000
		}
		event := fmt.Sprintf("60000000-0000-4000-8000-%012x", i)
		row := func(stage string, ms int64, ref string) stageEvidence {
			r := stageEvidence{receiverRecord: receiverRecord{Event: event, Stage: stage, Time: sent + ms, Proof: hash(ref, i)}}
			if stage == "ticket" || stage == "signed" {
				r.Ticket = hash("case", i)
			}
			return r
		}
		record(0, row("sent", 0, "sent"))
		if i == n+1 {
			continue
		}
		if i == 1 {
			record(0, row("sent", 90000, "retry"))
		}
		received := row("received", 10000, "received")
		if i == 1 {
			received.Time = sent + 30001
		} // one documented late receipt
		record(1, received)
		if i == 2 {
			record(1, received)
			record(1, row("received", 11000, "copy"))
		}
		query := row("queryable", 40000, "queryable")
		record(1, query)
		if i == 3 {
			correction := row("queryable", 41000, "correction")
			correction.Replaces = query.Proof
			record(1, correction)
		}
		ticket := row("ticket", 90000, "ticket")
		record(1, ticket)
		signed := row("signed", 120000, "signed")
		if issues {
			switch i {
			case 1:
				extra := row("ticket", 100000, "duplicate")
				extra.Ticket = hash("duplicate-case", i)
				record(1, extra)
			case 2:
				signed.Ticket = hash("wrong-case", i)
			case 3:
				continue
			case 4:
				withdrawal := row("queryable", 60000, "withdraw")
				withdrawal.Withdraw = true
				withdrawal.Replaces = query.Proof
				record(1, withdrawal)
			}
		}
		record(2, signed)
	}
	return parts
}

func signStageFixture(parts []stageExtract) (stagePin, []signedStage, error) {
	pin := stagePin{Receiver: parts[0].Receiver, Authorization: parts[0].Authorization, AsOf: parts[0].AsOf,
		SenderHash: trialprotocol.HashHex(stageMessage(parts[0])), Keys: map[string]string{}}
	var signed []signedStage
	for _, e := range parts {
		pub, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return stagePin{}, nil, err
		}
		sig := ed25519.Sign(key, stageMessage(e))
		clear(key)
		pin.Keys[e.Role] = hex.EncodeToString(pub)
		signed = append(signed, signedStage{e, hex.EncodeToString(sig)})
	}
	return pin, signed, nil
}

// SyntheticStageFiles uses one-time test keys. It never accepts outside
// material for signing or returns the private keys.
func SyntheticStageFiles(now time.Time, issues bool) ([]byte, []byte, error) {
	pins := stageRoster{Format: stageFormat}
	bundle := stageBundle{Format: stageFormat}
	for i, name := range []string{"north", "south"} {
		p, extracts, err := signStageFixture(stageFixture(name, now.UnixMilli(), 100, issues && i == 1))
		if err != nil {
			return nil, nil, err
		}
		pins.Receivers = append(pins.Receivers, p)
		bundle.Extracts = append(bundle.Extracts, extracts...)
	}
	roots, err := json.Marshal(pins)
	if err != nil {
		return nil, nil, err
	}
	data, err := json.Marshal(bundle)
	return roots, data, err
}
