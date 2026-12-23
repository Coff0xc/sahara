package hivm

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/Coff0xc/sahara/internal/casework"
)

const caseDriveName = "case-input.img"
const caseDriveSize = 512

type CaseDrive struct {
	Version int    `json:"version"`
	Task    string `json:"task"`
	Digest  string `json:"before_sha256"`
}

func caseTask(task string) bool {
	event, ok := strings.CutPrefix(task, "case-")
	return ok && casework.ValidID(event)
}

func newCaseDrive(request PoolRequest) ([]byte, error) {
	if !request.CaseReplay || !caseTask(request.Task) || !validSHA256(request.BeforeSHA256) {
		return nil, errors.New("invalid case replay input")
	}
	var sector [caseDriveSize]byte
	wire, err := json.Marshal(CaseDrive{Version: 1, Task: request.Task, Digest: request.BeforeSHA256})
	if err != nil || len(wire) >= len(sector) {
		return nil, errors.New("case replay input exceeds a sector")
	}
	copy(sector[:], wire)
	return sector[:], nil
}

// ReadCaseDrive consumes the single immutable sector provided to the guest.
func ReadCaseDrive(reader io.Reader) (CaseDrive, error) {
	var view CaseDrive
	var sector [caseDriveSize]byte
	if _, err := io.ReadFull(reader, sector[:]); err != nil {
		return view, err
	}
	raw := bytes.TrimRight(sector[:], "\x00")
	if len(raw) == len(sector) || decodePoolJSON(raw, &view) != nil ||
		view.Version != 1 || !caseTask(view.Task) || !validSHA256(view.Digest) {
		return CaseDrive{}, errors.New("invalid case replay drive")
	}
	return view, nil
}
