package control

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"io"
	"reflect"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

const stageFormat = "sahara-synthetic-receiver-stages-v1"

var stageRoles = [3]string{"sender", "receiver", "signoff"}

type stagePin struct {
	Receiver      string            `json:"receiver_sha256"`
	Authorization string            `json:"authorization_sha256"`
	AsOf          int64             `json:"as_of_ms"`
	SenderHash    string            `json:"sender_extract_sha256"`
	Keys          map[string]string `json:"public_keys"`
}
type stageRoster struct {
	Format    string     `json:"format"`
	Receivers []stagePin `json:"receivers"`
}
type signedStage struct {
	Body      stageExtract `json:"extract"`
	Signature string       `json:"signature_hex"`
}
type stageBundle struct {
	Format   string        `json:"format"`
	Extracts []signedStage `json:"extracts"`
}

type ReceiverStageReview struct {
	Receivers []stageSummary `json:"receivers"`
	Met       bool           `json:"synthetic_thresholds_met"`
	Field     bool           `json:"field_authorized"`
	Human     bool           `json:"human_acceptance"`
	Send      bool           `json:"external_delivery_enabled"`
}

func stageMessage(p stageExtract) []byte {
	raw, _ := json.Marshal(p)
	return append([]byte(stageFormat+"\n"), raw...)
}

func decodeStages(in io.Reader, limit int64, out any) bool {
	data, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil || int64(len(data)) > limit || !utf8.Valid(data) || canonical.ValidateUniqueJSONKeys(data) != nil {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(out) != nil {
		return false
	}
	// Reject case-insensitive aliases and explicit nulls on omitted fields.
	canonicalShape, err := json.Marshal(out)
	var got, want any
	return err == nil && json.Unmarshal(data, &got) == nil && json.Unmarshal(canonicalShape, &want) == nil && reflect.DeepEqual(got, want)
}

// ReviewReceiverStages only evaluates synthetic material. Keys, the full
// receiver roster and the sender ledger digest are pinned separately from
// the three independently signed extracts. A missing receiver is an error.
func ReviewReceiverStages(pins, in io.Reader, now time.Time) (ReceiverStageReview, error) {
	var roster stageRoster
	var bundle stageBundle
	var empty ReceiverStageReview
	if !decodeStages(pins, 64<<10, &roster) || roster.Format != stageFormat || len(roster.Receivers) < 1 || len(roster.Receivers) > 16 ||
		!decodeStages(in, 4<<20, &bundle) || bundle.Format != stageFormat || len(bundle.Extracts) != len(roster.Receivers)*3 {
		return empty, errStageLedger
	}
	allKeys := map[string]bool{}
	receivers := map[string]stagePin{}
	for _, pin := range roster.Receivers {
		if !stageHash(pin.Receiver) || !stageHash(pin.Authorization) || pin.Receiver == pin.Authorization || !stageHash(pin.SenderHash) ||
			pin.AsOf <= 0 || pin.AsOf > now.UnixMilli() || receivers[pin.Receiver].Receiver != "" || len(pin.Keys) != 3 {
			return empty, errStageLedger
		}
		for _, role := range stageRoles {
			key := pin.Keys[role]
			if !stageHash(key) || allKeys[key] {
				return empty, errStageLedger
			}
			allKeys[key] = true
		}
		receivers[pin.Receiver] = pin
	}
	verified := map[string][]stageExtract{}
	total := 0
	proofOwners := map[string]string{}
	for _, part := range bundle.Extracts {
		e := part.Body
		pin, ok := receivers[e.Receiver]
		index := slices.Index(stageRoles[:], e.Role)
		total += len(e.Records)
		if !ok || index < 0 || e.AsOf != pin.AsOf || e.Authorization != pin.Authorization || e.Records == nil || total > 10000 {
			return empty, errStageLedger
		}
		if verified[e.Receiver] == nil {
			verified[e.Receiver] = make([]stageExtract, 3)
		}
		if verified[e.Receiver][index].Role != "" {
			return empty, errStageLedger
		}
		msg := stageMessage(e)
		pub, err := hex.DecodeString(pin.Keys[e.Role])
		signature, sigErr := hex.DecodeString(part.Signature)
		if err != nil || sigErr != nil || hex.EncodeToString(signature) != part.Signature || !ed25519.Verify(ed25519.PublicKey(pub), msg, signature) ||
			e.Role == "sender" && trialprotocol.HashHex(msg) != pin.SenderHash {
			return empty, errStageLedger
		}
		for _, r := range e.Records {
			if owner, exists := proofOwners[r.Proof]; exists && owner != e.Receiver {
				return empty, errStageLedger
			}
			proofOwners[r.Proof] = e.Receiver
		}
		verified[e.Receiver][index] = e
	}
	review := ReceiverStageReview{Met: true}
	for _, pin := range roster.Receivers {
		parts := verified[pin.Receiver]
		s, err := reduceStages(parts, now)
		if err != nil {
			return empty, err
		}
		s.Manifest = pin.SenderHash
		s.ReceiverExtract = trialprotocol.HashHex(stageMessage(parts[1]))
		s.SignoffExtract = trialprotocol.HashHex(stageMessage(parts[2]))
		review.Receivers = append(review.Receivers, s)
		review.Met = review.Met && s.Met
	}
	return review, nil
}
