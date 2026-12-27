package backup

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

const receiptName = "control-backup-rehearsal.json"

type RehearsalStatus struct {
	State      string `json:"state"`
	VerifiedAt int64  `json:"verified_at,omitempty"`
}

type receipt struct {
	VerifiedAt int64  `json:"verified_at"`
	MAC        string `json:"mac"`
}

func receiptTag(key string, stamp int64) string {
	mac := hmac.New(sha256.New, []byte(key))
	fmt.Fprintf(mac, "sahara-control-rehearsal-v1/%d", stamp)
	return hex.EncodeToString(mac.Sum(nil))
}

// RecordRehearsal stores only the time of a completed local rehearsal. No
// media paths, filenames, raw evidence, or account data leave the backup job.
func RecordRehearsal(dir, key string, verified time.Time) error {
	if len(key) < 32 || verified.Unix() <= 0 {
		return errors.New("invalid backup receipt")
	}
	if err := privatefile.CheckDirectory(dir); err != nil {
		return err
	}
	target := filepath.Join(dir, receiptName)
	if _, err := privatefile.StatRegular(target); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	data, err := json.Marshal(receipt{verified.Unix(), receiptTag(key, verified.Unix())})
	if err != nil {
		return err
	}
	temp := filepath.Join(dir, ".backup-receipt-"+rand.Text())
	if err := privatefile.WriteExclusive(temp, data); err != nil {
		return err
	}
	defer os.Remove(temp)
	if err := os.Rename(temp, target); err != nil {
		return err
	}
	return syncDirectory(dir)
}

func LastRehearsal(dir, key string, now time.Time) RehearsalStatus {
	invalid := RehearsalStatus{State: "unknown"}
	path := filepath.Join(dir, receiptName)
	info, err := privatefile.StatRegular(path)
	if errors.Is(err, os.ErrNotExist) {
		return RehearsalStatus{State: "unreported"}
	}
	if err != nil || info.Size() > 512 || len(key) < 32 {
		return invalid
	}
	f, err := os.Open(path)
	if err != nil {
		return invalid
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 513))
	var r receipt
	if err != nil || len(raw) > 512 || json.Unmarshal(raw, &r) != nil || r.VerifiedAt <= 0 || r.VerifiedAt > now.Unix() ||
		!hmac.Equal([]byte(r.MAC), []byte(receiptTag(key, r.VerifiedAt))) {
		return invalid
	}
	return RehearsalStatus{State: "recorded", VerifiedAt: r.VerifiedAt}
}
