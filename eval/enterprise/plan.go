package main

import (
	"bytes"
	"encoding/json"
	"io"
	"runtime"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/storage"
)

func runPlan(in io.Reader, out io.Writer, now time.Time) int {
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil || len(raw) > limit {
		return 2
	}
	var preview enterprise.PlanPreview
	if len(bytes.TrimSpace(raw)) == 0 {
		preview = enterprise.IsolatedDemo()
	} else {
		var f enterprise.PlanReplay
		if enterprise.Decode(bytes.NewReader(raw), &f) != nil {
			return 2
		}
		available, err := storage.Available(".")
		if err != nil {
			available = 0
		}
		local := enterprise.LocalResources{CPUs: runtime.NumCPU(), FreeMiB: available >> 20, DiskFloorMiB: int64(config.Defaults().MinimumDiskMB)}
		preview, err = enterprise.CompilePlan(f.Request, f.Directory, local, now)
		if err != nil {
			return 2
		}
	}
	if json.NewEncoder(out).Encode(preview) != nil {
		return 2
	}
	if len(preview.Blockers) > 0 {
		return 1
	}
	return 0
}
