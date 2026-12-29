package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/federation"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

// Every invocation owns one new private drill directory. No path, credential
// or wall-clock override is read from the rehearsal document.
func runOffline(in io.Reader, out io.Writer, now time.Time) (code int) {
	drill, err := federation.DecodeOffline(in)
	if err != nil {
		return 2
	}
	dir, err := privatefile.MkdirTemp("", "sahara-offline-")
	if err != nil {
		return 2
	}
	defer func() {
		for _, suffix := range []string{"-journal", "-wal", "-shm", ""} {
			if err := os.Remove(filepath.Join(dir, federation.OfflineFile+suffix)); err != nil && !os.IsNotExist(err) {
				code = 2
			}
		}
		if os.Remove(dir) != nil {
			code = 2
		}
	}()
	ctx := context.Background()
	var key [32]byte
	if _, err = rand.Read(key[:]); err != nil {
		return 2
	}
	db, err := federation.OpenOffline(ctx, dir, key, drill.Grant, true)
	if err != nil {
		return 2
	}
	defer func() {
		if db != nil && db.Close() != nil {
			code = 2
		}
	}()
	history := make([]federation.OfflineResult, 0, len(drill.Steps))
	for _, step := range drill.Steps {
		if step.Restart {
			if db.Close() != nil {
				return 2
			}
			db, err = federation.OpenOffline(ctx, dir, key, drill.Grant, false)
			if err != nil {
				return 2
			}
		}
		current, err := db.Advance(ctx, step)
		if err != nil {
			return 2
		}
		current.Restart = step.Restart
		history = append(history, current)
		if current.Phase == "paused" {
			code = 1
		}
	}
	if history[len(history)-1].Phase != "review_only" {
		code = 1
	}
	if json.NewEncoder(out).Encode(map[string]any{
		"format": "sahara-offline-report-v1", "source": drill.Source, "simulated_time": true,
		"field_authorized": false, "checked_at": now.UTC(), "scope": drill.Grant.Home,
		"confirmed_at": drill.Grant.Confirmed.UTC(), "timeline": history,
	}) != nil {
		return 2
	}
	return code
}
