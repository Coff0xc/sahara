package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

func stageDirectory(path string) bool {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.HasPrefix(filepath.ToSlash(path), "//") {
		return false
	}
	resolved, err := filepath.EvalSymlinks(path)
	return err == nil && (resolved == path || runtime.GOOS == "windows" && strings.EqualFold(resolved, path))
}

func runReceiverStages(args []string, in io.Reader, out io.Writer, now time.Time) int {
	if len(args) != 2 {
		return 2
	}
	dir := args[1]
	file := filepath.Join(dir, "sahara-receiver-pins.json")
	switch args[0] {
	case "sample", "sample-issues":
		if !stageDirectory(filepath.Dir(dir)) || filepath.Clean(dir) != dir || privatefile.Mkdir(dir) != nil {
			return 2
		}
		pins, raw, err := control.SyntheticStageFiles(now, args[0] == "sample-issues")
		if err != nil || privatefile.WriteExclusive(file, pins) != nil {
			return 2
		}
		if _, err = out.Write(append(raw, '\n')); err != nil {
			return 2
		}
		return 0
	case "check":
		if !stageDirectory(dir) || privatefile.CheckDirectory(dir) != nil {
			return 2
		}
		before, err := privatefile.StatRegular(file)
		if err != nil {
			return 2
		}
		f, err := os.Open(file)
		if err != nil {
			return 2
		}
		defer f.Close()
		opened, err := f.Stat()
		if err != nil || !os.SameFile(before, opened) {
			return 2
		}
		review, err := control.ReviewReceiverStages(f, in, now)
		if err != nil || json.NewEncoder(out).Encode(review) != nil {
			return 2
		}
		if !review.Met {
			return 1
		}
		return 0
	default:
		return 2
	}
}
