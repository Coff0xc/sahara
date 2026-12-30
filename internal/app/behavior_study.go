package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/study"
)

const behaviorHelp = `Offline task-summary research. Only consented, de-identified aggregates or
synthetic fixtures. No raw events, user identification or automatic actions.
  example  --axis actor|family|framework --directory NEW_ABSOLUTE_DIRECTORY
  register --plan FILE
  predict  --plan FILE --plan-sha256 HEX --data FILE --development FILE
  score    --plan FILE --plan-sha256 HEX --data FILE --development FILE
           --predictions-sha256 HEX --truth FILE [--truth-sha256 HEX]
           [--html NEW.behavior.html]

Each FILE is an absolute, private path ending in .behavior.json. Use separate
files. Keep test labels with an independent reviewer until predictions are
frozen. Preserve registration, prediction and truth digests independently.
The truth digest is required for non-fixture research input.
Output is JSON. The prediction ledger contains pseudonymous study references.
`

var (
	errBehaviorCommand = errors.New("invalid arguments for study-baseline. See study-baseline --help")
	errBehaviorFiles   = errors.New("study-baseline requires distinct private local files, a new example directory or a new private report path")
)

func parseBehaviorOptions(args []string) (map[string]string, error) {
	if len(args) == 0 || len(args) > 17 {
		return nil, errBehaviorCommand
	}
	want := []string{"plan"}
	switch args[0] {
	case "example":
		want = []string{"axis", "directory"}
	case "register":
	case "predict", "score":
		want = append(want, "plan-sha256", "data", "development")
		if args[0] == "score" {
			want = append(want, "predictions-sha256", "truth")
		}
	default:
		return nil, errBehaviorCommand
	}
	m := map[string]string{}
	for i := 1; i < len(args); i++ {
		k, v, inline := strings.Cut(args[i], "=")
		name, prefixed := strings.CutPrefix(k, "--")
		if !prefixed || (!slices.Contains(want, name) && !(args[0] == "score" && (name == "html" || name == "truth-sha256"))) || m[name] != "" {
			return nil, errBehaviorCommand
		}
		if !inline {
			i++
			if i == len(args) {
				return nil, errBehaviorCommand
			}
			v = args[i]
		}
		if v == "" || strings.HasPrefix(v, "--") || len(v) > 8192 {
			return nil, errBehaviorCommand
		}
		m[name] = v
	}
	for _, key := range want {
		if m[key] == "" {
			return nil, errBehaviorCommand
		}
	}
	return m, nil
}

func readBehaviorFile(ctx context.Context, path string) ([]byte, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	const suffix = ".behavior.json"
	if privateDirLocation(path) != "" || !strings.HasSuffix(path, suffix) || filepath.Base(path) == suffix {
		return nil, errBehaviorFiles
	}
	folder, err := planBackupFolder(filepath.Dir(path))
	if err != nil || folder.create {
		return nil, errBehaviorFiles
	}
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return nil, errBehaviorFiles
	}
	before, err := f.Stat()
	if err != nil || before.Size() <= 0 || before.Size() > study.BehaviorMaxBytes {
		f.Close()
		return nil, errBehaviorFiles
	}
	buf, readErr := io.ReadAll(io.LimitReader(f, study.BehaviorMaxBytes+1))
	closeErr := f.Close()
	if readErr != nil || closeErr != nil || int64(len(buf)) != before.Size() {
		return nil, errBehaviorFiles
	}
	current, err := storage.OpenPrivate(path)
	if err != nil {
		return nil, errBehaviorFiles
	}
	now, err := current.Stat()
	if current.Close() != nil || err != nil || !os.SameFile(now, before) || !now.ModTime().Equal(before.ModTime()) ||
		before.Size() != now.Size() || folder.check(ctx) != nil {
		return nil, errBehaviorFiles
	}
	return buf, nil
}

func writeBehaviorExample(ctx context.Context, m map[string]string, out io.Writer) error {
	files, err := study.BehaviorExample(m["axis"])
	if err != nil {
		return errBehaviorCommand
	}
	plan, err := study.FreezeBehavior(files.Plan)
	if err != nil {
		return err
	}
	path := m["directory"]
	dir, err := planBackupFolder(path)
	if err != nil || !dir.create {
		return errBehaviorFiles
	}
	dir, err = dir.prepared(ctx)
	if err != nil {
		return errBehaviorFiles
	}
	for _, file := range []struct {
		key string
		raw []byte
	}{
		{"plan", files.Plan}, {"data", files.Data}, {"development", files.Development}, {"truth", files.Truth},
	} {
		if dir.check(ctx) != nil || privatefile.WriteExclusive(filepath.Join(path, file.key+".behavior.json"), file.raw) != nil {
			return errBehaviorFiles
		}
	}
	if err = syncUpdateDir(path); err != nil || dir.check(ctx) != nil {
		return errBehaviorFiles
	}
	return json.NewEncoder(out).Encode(plan.Registration())
}

func behaviorReportTarget(ctx context.Context, path string) (backupFolder, error) {
	if !strings.HasSuffix(path, ".behavior.html") || filepath.Base(path) == ".behavior.html" || privateDirLocation(path) != "" {
		return backupFolder{}, errBehaviorFiles
	}
	folder, err := planBackupFolder(filepath.Dir(path))
	if err != nil || folder.create || folder.check(ctx) != nil {
		return backupFolder{}, errBehaviorFiles
	}
	if _, err = os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return backupFolder{}, errBehaviorFiles
	}
	return folder, nil
}

func runBehaviorStudy(ctx context.Context, args []string, stdout io.Writer) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		_, err := io.WriteString(stdout, behaviorHelp)
		return err
	}
	opts, err := parseBehaviorOptions(args)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if args[0] == "example" {
		return writeBehaviorExample(ctx, opts, stdout)
	}
	// Do not stat or read the truth file until the computed prediction
	// digest agrees with the one retained independently by the scorer.
	names := []string{"plan", "data", "development", "truth", "html"}
	for i, name := range names {
		if opts[name] == "" {
			continue
		}
		for _, other := range names[:i] {
			if strings.EqualFold(opts[name], opts[other]) {
				return errBehaviorFiles
			}
		}
	}
	raw, err := readBehaviorFile(ctx, opts["plan"])
	if err != nil {
		return err
	}
	experiment, err := study.FreezeBehavior(raw)
	if err != nil {
		return err
	}
	output := json.NewEncoder(stdout)
	registered := experiment.Registration()
	if args[0] == "register" {
		if err := ctx.Err(); err != nil {
			return err
		}
		return output.Encode(registered)
	}
	if registered.PlanSHA256 != opts["plan-sha256"] {
		return study.ErrBehaviorPin
	}
	data, err := readBehaviorFile(ctx, opts["data"])
	if err != nil {
		return err
	}
	development, err := readBehaviorFile(ctx, opts["development"])
	if err != nil {
		return err
	}
	if args[0] == "predict" {
		result, err := experiment.Predict(data, development)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return output.Encode(result)
	}
	var folder backupFolder
	score, err := experiment.ScoreWithTruthPin(data, development, opts["predictions-sha256"], opts["truth-sha256"], func() ([]byte, error) {
		// Preflight the report destination after the blind prediction check
		// and before reading sealed truth that could not be reported there.
		if path := opts["html"]; path != "" {
			var err error
			folder, err = behaviorReportTarget(ctx, path)
			if err != nil {
				return nil, err
			}
		}
		return readBehaviorFile(ctx, opts["truth"])
	})
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if path := opts["html"]; path != "" {
		doc, err := behaviorScorePage(score)
		if err != nil || folder.check(ctx) != nil || privatefile.WriteExclusive(path, doc) != nil || syncUpdateDir(folder.path) != nil || folder.check(ctx) != nil {
			return errBehaviorFiles
		}
	}
	return output.Encode(score)
}
