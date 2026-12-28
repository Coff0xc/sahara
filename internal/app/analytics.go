package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Coff0xc/sahara/internal/analytics"
)

var errAnalyticsArgs = errors.New("analytics requires plan, ingest, status, query or retain with private local paths. See analytics <command> --help")

// Inspect ancestors from the volume down before resolving the selected
// directory. Never follow a Windows junction to learn whether a site exists.
// Only the selected branch matters: a sibling site must not block the store.
func analyticsDirectory(path string, target bool) bool {
	if path == "" || strings.HasPrefix(filepath.ToSlash(path), "//") {
		return false
	}
	abs, err := filepath.Abs(path)
	if err != nil || !localSelfTestVolume(abs) || filepath.Dir(abs) == abs {
		return false
	}
	chain := []string{}
	for p := abs; filepath.Dir(p) != p; p = filepath.Dir(p) {
		chain = append(chain, p)
	}
	for i := len(chain) - 1; i >= 0; i-- {
		name := chain[i]
		info, err := os.Lstat(name)
		if err != nil {
			return false
		}
		if runtime.GOOS == "darwin" && i > 0 && (name == "/var" || name == "/tmp") && info.Mode()&os.ModeSymlink != 0 {
			if resolved, err := filepath.EvalSymlinks(name); err == nil && resolved == "/private"+name {
				continue
			}
		}
		if !info.IsDir() || privateDirRedirected(name) {
			return false
		}
	}
	if !target {
		return true
	}
	if !separateUpdateRoot(filepath.Join(abs, "analytics.db")) {
		return false
	}
	for _, dir := range chain {
		for _, marker := range []string{fleetNodeManifest, fleetAdminManifest, "role.lock", restartFile} {
			if _, err := os.Lstat(filepath.Join(dir, marker)); !errors.Is(err, os.ErrNotExist) {
				return false
			}
		}
	}
	return true
}

func runAnalytics(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) < 1 {
		return errAnalyticsArgs
	}
	fs := flag.NewFlagSet("analytics "+args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var source, store, approval, from, to, bucket, protocol, before string
	var first, last int64
	fs.StringVar(&store, "store", "", "dedicated private directory for secondary statistics")
	switch args[0] {
	case "plan", "ingest":
		fs.StringVar(&source, "source", "", "local private ECS export directory, not a URL or control directory")
		fs.Int64Var(&first, "from-page", 0, "first page (plan default: next unconsumed page)")
		fs.Int64Var(&last, "through-page", 0, "last page included (plan default: up to 64 pages)")
		if args[0] == "ingest" {
			fs.StringVar(&approval, "approve-sha256", "", "required exact plan digest, with explicit first and last pages")
		}
	case "status":
	case "query":
		fs.StringVar(&from, "from", "", "first UTC day YYYY-MM-DD, inclusive")
		fs.StringVar(&to, "to", "", "UTC day YYYY-MM-DD, exclusive")
		fs.StringVar(&bucket, "bucket", "day", "hour (up to 31 days), day or month (up to 3660 days)")
		fs.StringVar(&protocol, "protocol", "", "http, ssh, mcp, redis, ftp, smtp, mysql or unknown (default all)")
	case "retain":
		fs.StringVar(&before, "before", "", "retire full UTC months before YYYY-MM-01 from the secondary store only")
		fs.StringVar(&approval, "approve-sha256", "", "omit to plan only, supply the reviewed exact digest to retire")
	default:
		return errAnalyticsArgs
	}
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(stderr)
			fs.PrintDefaults()
			return nil
		}
		return errAnalyticsArgs
	}
	// Do not echo raw invalid values or silently accept a repeated range,
	// store, source, filter or confirmation option.
	flags := 0
	for _, arg := range args[1:] {
		if strings.HasPrefix(arg, "-") {
			flags++
		}
	}
	invalid := false
	fs.Visit(func(f *flag.Flag) {
		if f.Value.String() == "" || (f.Name == "from-page" || f.Name == "through-page") && f.Value.String() == "0" {
			invalid = true
		}
	})
	if invalid || fs.NArg() != 0 || flags != fs.NFlag() || store == "" || first < 0 || last < 0 {
		return errAnalyticsArgs
	}
	if !analyticsDirectory(store, true) || source != "" && !analyticsDirectory(source, false) {
		return analytics.ErrPath
	}
	if (args[0] == "ingest" || args[0] == "retain" && approval != "") && !privateDirVolume(store) {
		return analytics.ErrPath
	}
	enc := json.NewEncoder(stdout)
	switch args[0] {
	case "plan", "ingest":
		if source == "" {
			return errAnalyticsArgs
		}
		c := analytics.Batch{Source: source, Store: store, From: first, Through: last, Approval: approval}
		var out analytics.Plan
		var err error
		if args[0] == "plan" {
			out, err = analytics.PlanBatch(ctx, c)
		} else {
			out, err = analytics.Ingest(ctx, c)
		}
		if err != nil {
			if out.State == "incomplete" {
				if encodeErr := enc.Encode(out); encodeErr != nil {
					return encodeErr
				}
			}
			return err
		}
		return enc.Encode(out)
	case "status":
		out, err := analytics.Status(ctx, store)
		if err != nil {
			return err
		}
		return enc.Encode(out)
	case "query":
		out, err := analytics.Query(ctx, analytics.Filter{Store: store, From: from, To: to, Bucket: bucket, Protocol: protocol})
		if err != nil {
			return err
		}
		return enc.Encode(out)
	case "retain":
		out, err := analytics.Retain(ctx, analytics.Retention{Store: store, Before: before, Approval: approval})
		if err != nil {
			return err
		}
		return enc.Encode(out)
	}
	return errAnalyticsArgs
}
