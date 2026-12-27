package app

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

const restartFile = "site-restart.json"
const restartHistorySize = 128

var errRestartJournal = errors.New("cannot authenticate or persist local restart history; keep the site stopped and check the private control files")
var restartRunID = regexp.MustCompile("^[A-Z2-7]{26}$")

type restartEvent struct {
	Sequence   int64  `json:"sequence"`
	Time       int64  `json:"unix"`
	Run        string `json:"run"`
	State      string `json:"state"`
	Role       string `json:"failed_role,omitempty"`
	Attempt    int    `json:"attempt"`
	Limit      int    `json:"limit"`
	RecoverWAL bool   `json:"recover_wal"`
}

type restartJournal struct {
	Events []restartEvent `json:"events"`
	MAC    string         `json:"mac"`
}

func (j restartJournal) tag(key string) string {
	body, _ := json.Marshal(j.Events)
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte("sahara/site-restart-history/v1\x00"))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

func loadRestartJournal(root, key string) (restartJournal, error) {
	var j restartJournal
	dir := filepath.Join(root, "control")
	if privatefile.CheckDirectory(dir) != nil || len(key) < 32 {
		return j, errRestartJournal
	}
	path := filepath.Join(dir, restartFile)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return j, nil
	}
	raw, err := readUpdateFile(path, 64<<10)
	if err != nil || json.Unmarshal(raw, &j) != nil || len(j.Events) == 0 || len(j.Events) > restartHistorySize || !hmac.Equal([]byte(j.tag(key)), []byte(j.MAC)) {
		return restartJournal{}, errRestartJournal
	}
	canonical, _ := json.Marshal(j)
	if !bytes.Equal(canonical, raw) {
		return restartJournal{}, errRestartJournal
	}
	for i, e := range j.Events {
		if !restartRunID.MatchString(e.Run) || e.Sequence < 1 || e.Time <= 0 || e.Attempt < 0 || e.Attempt > e.Limit || e.Limit < 1 || e.Limit > maxRestartLimit ||
			i > 0 && (e.Sequence != j.Events[i-1].Sequence+1 || e.Time < j.Events[i-1].Time) {
			return restartJournal{}, errRestartJournal
		}
		switch e.Role {
		case "", "control", "sensor", "terminal":
		default:
			return restartJournal{}, errRestartJournal
		}
		switch e.State {
		case "starting", "running", "unexpected_exit", "stopped_for_restart", "backoff", "cancelled", "group_failed", "limit_reached",
			"program_changed", "role_busy", "port_busy", "profile_changed", "certificate_invalid", "check_failed", "wal_blocked", "wal_rehearsal", "wal_verified", "wal_failed":
		default:
			return restartJournal{}, errRestartJournal
		}
	}
	return j, nil
}

// Keep an authenticated rolling record in its own private file even when
// control.db is stopped or awaiting recovery. Never log paths or raw errors.
func (p *restartPolicy) record(root, state string) error {
	if privatefile.CheckDirectory(root) != nil || requireSiteActive(root) != nil {
		return errRestartJournal
	}
	current, err := loadRestartJournal(root, p.key)
	if err != nil || current.MAC != p.lastMAC {
		return errRestartJournal
	}
	seq := int64(1)
	if n := len(current.Events); n > 0 {
		prev := current.Events[n-1]
		seq = prev.Sequence + 1
		if seq <= 0 || prev.Time > time.Now().Unix() {
			return errRestartJournal
		}
	}
	if len(current.Events) >= restartHistorySize {
		current.Events = current.Events[1:]
	}
	event := restartEvent{Sequence: seq, Time: time.Now().Unix(), Run: p.runID, State: state, Role: p.failed, Attempt: p.attempt, Limit: p.limit, RecoverWAL: p.wal}
	current.Events = append(current.Events, event)
	current.MAC = current.tag(p.key)
	raw, err := json.Marshal(current)
	if err != nil || len(raw) > 64<<10 {
		return errRestartJournal
	}
	dir := filepath.Join(root, "control")
	tmp := filepath.Join(dir, ".restart-"+rand.Text())
	if privatefile.WriteExclusive(tmp, raw) != nil {
		return errRestartJournal
	}
	defer os.Remove(tmp)
	if os.Rename(tmp, filepath.Join(dir, restartFile)) != nil || syncUpdateDir(dir) != nil {
		return errRestartJournal
	}
	p.lastMAC = current.MAC
	return nil
}
