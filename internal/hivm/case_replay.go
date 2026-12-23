package hivm

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"slices"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/job"
)

const (
	caseWorldSize     = 3 * caseDriveSize
	caseResultName    = "case-result.img"
	caseResultMissing = "missing"
	caseResultInvalid = "invalid"
	caseResultMatched = "matched"
)

// CaseWorld is the allowlisted portion of a retained business revision. It has
// neither free-form request data nor executable instructions.
type CaseWorld struct {
	Proof    casework.BusinessProof `json:"proof"`
	Protocol string                 `json:"protocol"`
	Action   string                 `json:"action"`
}

func (w CaseWorld) valid(site string) bool {
	if w.Proof.Site != site || !w.Proof.ValidAt(w.Proof.SnapshotMS) || w.Proof.ReplyStatus != 200 ||
		!slices.Contains([]string{"approved", "reapproved"}, w.Proof.State) {
		return false
	}
	switch w.Protocol {
	case "http", "ssh":
		return slices.Contains([]string{job.Open, job.List, job.Preview}, w.Action)
	case "mcp":
		return w.Action == job.Receipt
	default:
		return false
	}
}

type caseWorldFrame struct {
	Lease string    `json:"lease"`
	World CaseWorld `json:"world"`
}

type caseReadReceipt struct {
	Version     int    `json:"version"`
	Lease       string `json:"lease"`
	Task        string `json:"task"`
	InputSHA256 string `json:"before_sha256"`
	Asset       string `json:"asset"`
	Generation  int    `json:"generation"`
	Revision    int    `json:"revision"`
	State       string `json:"state"`
	SourceEvent string `json:"source_event"`
	Decision    string `json:"decision"`
}

func (req PoolRequest) replayEnabled() bool { return req.ReplayWorld != (CaseWorld{}) }

func (req PoolRequest) caseAssetBytes() int64 {
	if req.replayEnabled() {
		return caseDriveSize + caseWorldSize + caseDriveSize
	}
	if req.CaseReplay {
		return caseDriveSize
	}
	return 0
}

func caseWorldDrive(lease PoolLease) ([]byte, error) {
	binding, err := newCaseDrive(lease.Request)
	if err != nil || !leaseID.MatchString(lease.ID) || !lease.Request.replayEnabled() ||
		!lease.Request.ReplayWorld.valid(lease.Request.ReplayWorld.Proof.Site) {
		return nil, errors.New("invalid lease for case state restore")
	}
	frame := make([]byte, caseWorldSize)
	if err := encodeCaseFrame(frame, caseWorldFrame{Lease: lease.ID, World: lease.Request.ReplayWorld}); err != nil {
		return nil, err
	}
	return append(binding, frame...), nil
}

func encodeCaseFrame(frame []byte, value any) error {
	raw, err := json.Marshal(value)
	if err != nil || len(raw) >= len(frame) {
		return errors.New("scoped case frame exceeds its fixed size")
	}
	copy(frame, raw)
	return nil
}

func decodeCaseFrame(reader io.Reader, frame []byte, value any) error {
	if _, err := io.ReadFull(reader, frame); err != nil {
		return err
	}
	raw := bytes.TrimRight(frame, "\x00")
	if len(raw) == len(frame) || decodePoolJSON(raw, value) != nil {
		return errors.New("invalid scoped case frame")
	}
	return nil
}

func restoreScopedRead(binding CaseDrive, restored caseWorldFrame) (caseReadReceipt, error) {
	proof := restored.World.Proof
	if !leaseID.MatchString(restored.Lease) || !restored.World.valid(proof.Site) {
		return caseReadReceipt{}, errors.New("restored case does not allow the scoped read")
	}
	return caseReadReceipt{Version: 1, Lease: restored.Lease, Task: binding.Task, InputSHA256: binding.Digest,
		Asset: proof.Asset, Generation: proof.Generation, Revision: proof.Revision, State: proof.State,
		SourceEvent: proof.SourceEvent, Decision: "read_verified"}, nil
}

// ReplayCaseRead restores a scoped read in the guest and writes one fixed-size
// receipt. It does not execute commands from the retained session.
func ReplayCaseRead(input io.Reader, output io.Writer) error {
	binding, err := ReadCaseDrive(input)
	if err != nil {
		return err
	}
	var frame [caseWorldSize]byte
	var restored caseWorldFrame
	if err := decodeCaseFrame(input, frame[:], &restored); err != nil {
		return err
	}
	receipt, err := restoreScopedRead(binding, restored)
	if err != nil {
		return err
	}
	var result [caseDriveSize]byte
	if err := encodeCaseFrame(result[:], receipt); err != nil {
		return err
	}
	n, err := output.Write(result[:])
	if err == nil && n != len(result) {
		return io.ErrShortWrite
	}
	return err
}

func verifyCaseResult(raw []byte, lease PoolLease) (status, digest string) {
	if len(raw) != caseDriveSize {
		return caseResultInvalid, ""
	}
	if bytes.Equal(raw, make([]byte, caseDriveSize)) {
		return caseResultMissing, ""
	}
	var frame [caseDriveSize]byte
	var actual caseReadReceipt
	if err := decodeCaseFrame(bytes.NewReader(raw), frame[:], &actual); err != nil {
		return caseResultInvalid, ""
	}
	binding := CaseDrive{Version: 1, Task: lease.Request.Task, Digest: lease.Request.BeforeSHA256}
	expected, err := restoreScopedRead(binding, caseWorldFrame{Lease: lease.ID, World: lease.Request.ReplayWorld})
	if err != nil || actual != expected {
		return caseResultInvalid, ""
	}
	sum := sha256.Sum256(raw)
	return caseResultMatched, hex.EncodeToString(sum[:])
}
