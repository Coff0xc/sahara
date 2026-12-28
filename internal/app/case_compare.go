package app

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

const caseCompareUsage = `sahara case-compare --public FILE.pub [--json] [--html NEW.case-compare.html] [--language zh|en] LEFT.json RIGHT.json
Offline only. Supply two authorized exports in private local storage and one independently trusted public key. Put the baseline first.
Zero means comparable, even if there are evidence gaps. A verified but incompatible pair returns a restricted explanation and a nonzero status.
仅离线运行。把授权导出的两个包放在私有本地目录，使用独立核对过的同一公钥。左份为参照，右份为待核对的导出。
可对照时返回零，仍可能存在证据缺口。两份均验签通过但不可对照时，只输出原因，返回非零。`

var (
	errCaseCompareUsage    = errors.New("invalid case-compare arguments. See case-compare --help")
	errCaseCompareKey      = errors.New("use a trusted local *.pub verification key in a private directory")
	errCaseCompareInput    = errors.New("use two distinct private local *.json files of at most 2 MiB each, outside managed data")
	errCaseCompareOutput   = errors.New("cannot confirm a new private *.case-compare.html report outside managed data")
	errCaseCompareMismatch = errors.New("the two verified exports cannot be compared. See the report for the reason")
)

type caseCompareOptions struct {
	public, left, right, html, language string
	json                                bool
}

func parseCaseCompare(args []string) (caseCompareOptions, error) {
	o := caseCompareOptions{language: "zh"}
	flags := flag.NewFlagSet("case-compare", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	seen := map[string]bool{}
	for name, dst := range map[string]*string{"public": &o.public, "language": &o.language, "html": &o.html} {
		flags.Func(name, "", func(s string) error {
			if seen[name] || strings.TrimSpace(s) == "" {
				return errCaseCompareUsage
			}
			seen[name] = true
			*dst = s
			return nil
		})
	}
	flags.BoolFunc("json", "", func(s string) error {
		if o.json || s != "true" {
			return errCaseCompareUsage
		}
		o.json = true
		return nil
	})
	err := flags.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		return o, flag.ErrHelp
	}
	if err != nil || flags.NArg() != 2 || !seen["public"] || o.language != "zh" && o.language != "en" {
		return o, errCaseCompareUsage
	}
	o.left, o.right = flags.Arg(0), flags.Arg(1)
	return o, nil
}

func caseComparePath(raw, suffix string, newOnly bool) (string, bool) {
	if !strings.HasSuffix(raw, suffix) || filepath.Base(raw) == suffix {
		return "", false
	}
	path, err := fleetAdminPath(raw, newOnly)
	if err != nil || !separateUpdateRoot(path) || !outsideSitesHistory(path) {
		return "", false
	}
	return path, true
}

func sameCaseInput(before, after os.FileInfo) bool {
	return after.Mode().IsRegular() && os.SameFile(before, after) &&
		before.Size() == after.Size() && before.ModTime().Equal(after.ModTime()) && before.Mode() == after.Mode()
}

func readCaseVerificationKey(path string, before os.FileInfo) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, errCaseCompareKey
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !sameCaseInput(before, opened) {
		return nil, errCaseCompareKey
	}
	raw, err := io.ReadAll(io.LimitReader(file, 2*ed25519.PublicKeySize+3))
	if err != nil || int64(len(raw)) != before.Size() {
		return nil, errCaseCompareKey
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	current, currentErr := caseVerificationKeyInfo(path)
	if err != nil || len(key) != ed25519.PublicKeySize || currentErr != nil || !sameCaseInput(before, current) {
		return nil, errCaseCompareKey
	}
	return key, nil
}

func (o caseCompareOptions) compare(ctx context.Context) (casework.Comparison, error) {
	var none casework.Comparison
	public, ok := caseComparePath(o.public, ".pub", false)
	if !ok {
		return none, errCaseCompareKey
	}
	keyInfo, err := caseVerificationKeyInfo(public)
	if err != nil || keyInfo.Size() < 2*ed25519.PublicKeySize || keyInfo.Size() > 2*ed25519.PublicKeySize+2 {
		return none, errCaseCompareKey
	}
	trusted, err := readCaseVerificationKey(public, keyInfo)
	if err != nil {
		return none, errCaseCompareKey
	}
	defer clear(trusted)
	var paths [2]string
	var files [2]*os.File
	var info [2]os.FileInfo
	for index, raw := range []string{o.left, o.right} {
		path, ok := caseComparePath(raw, ".json", false)
		if !ok {
			return none, errCaseCompareInput
		}
		f, err := storage.OpenPrivate(path)
		if err != nil {
			return none, errCaseCompareInput
		}
		defer f.Close()
		stat, err := f.Stat()
		if err != nil || stat.Size() <= 0 || stat.Size() > casework.MaxBundleBytes || os.SameFile(keyInfo, stat) ||
			index == 1 && os.SameFile(info[0], stat) {
			return none, errCaseCompareInput
		}
		files[index], paths[index], info[index] = f, path, stat
	}
	if err := ctx.Err(); err != nil {
		return none, err
	}
	result, err := casework.Compare(files[0], files[1], ed25519.PublicKey(trusted))
	if err != nil {
		return none, err
	}
	finalKey, err := caseVerificationKeyInfo(public)
	finalPublic, ok := caseComparePath(public, ".pub", false)
	if err != nil || !sameCaseInput(keyInfo, finalKey) || !ok || finalPublic != public {
		return none, errCaseCompareKey
	}
	for i, path := range paths {
		resolved, ok := caseComparePath(path, ".json", false)
		if !ok || resolved != path {
			return none, errCaseCompareInput
		}
		current, err := storage.OpenPrivate(path)
		if err != nil {
			return none, errCaseCompareInput
		}
		after, err := current.Stat()
		current.Close()
		if err != nil || !sameCaseInput(info[i], after) {
			return none, errCaseCompareInput
		}
	}
	return result, nil
}

func runCaseCompare(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	o, err := parseCaseCompare(args)
	if errors.Is(err, flag.ErrHelp) {
		_, err = fmt.Fprintln(stdout, caseCompareUsage)
		return err
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var destination fleetOutput
	if o.html != "" {
		var ok bool
		o.html, ok = caseComparePath(o.html, ".case-compare.html", true)
		if !ok {
			return errCaseCompareOutput
		}
		destination, err = pinFleetOutput(o.html)
		if err != nil {
			return errCaseCompareOutput
		}
	}
	result, err := o.compare(ctx)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if o.html != "" {
		body, err := o.page(result)
		stable := func(newOnly bool) bool {
			path, ok := caseComparePath(o.html, ".case-compare.html", newOnly)
			return ok && path == o.html && destination.unchanged(newOnly)
		}
		if err != nil || ctx.Err() != nil || !stable(true) || privatefile.WriteExclusive(o.html, body) != nil ||
			!stable(false) || syncUpdateDir(filepath.Dir(o.html)) != nil {
			return errCaseCompareOutput
		}
	}
	if o.json {
		err = json.NewEncoder(stdout).Encode(result)
	} else {
		_, err = io.WriteString(stdout, o.summary(result))
	}
	if err != nil {
		return errors.New("could not write the complete comparison to standard output")
	}
	if !result.Comparable {
		return errCaseCompareMismatch
	}
	return nil
}
