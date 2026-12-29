package main

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/fleet"
)

func runLifecycle(in io.Reader, out io.Writer, now time.Time) int {
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil || len(data) > limit {
		return 2
	}
	var replay fleet.LifecycleReplay
	var shape map[string]any
	if enterprise.Decode(bytes.NewReader(data), &replay) != nil || json.Unmarshal(data, &shape) != nil || !lifecycleKeys(shape) {
		return 2
	}
	report, err := replay.Check(now)
	if err != nil || json.NewEncoder(out).Encode(report) != nil {
		return 2
	}
	if len(report.Blockers) > 0 {
		return 1
	}
	return 0
}

// Reject nulls and case aliases rather than silently accepting overwritten
// or missing measurements. Unknown fields are rejected by enterprise.Decode.
func lifecycleKeys(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case map[string]any:
		for key, item := range v {
			if strings.ToLower(key) != key || !lifecycleKeys(item) {
				return false
			}
		}
	case []any:
		for _, item := range v {
			if !lifecycleKeys(item) {
				return false
			}
		}
	}
	return true
}
