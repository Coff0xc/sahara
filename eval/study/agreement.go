package main

import (
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Coff0xc/sahara/internal/study"
)

var errAgreementFile = errors.New("expected distinct bounded local agreement JSON and JSONL files")

func agreementFile(name, suffix string, limit int64) (*os.File, os.FileInfo, error) {
	if !strings.HasSuffix(name, suffix) || strings.HasPrefix(filepath.FromSlash(name), `\\`) || strings.Contains(name[len(filepath.VolumeName(name)):], ":") {
		return nil, nil, errAgreementFile
	}
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, nil, errAgreementFile
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, nil, errAgreementFile
	}
	if current, err := f.Stat(); err != nil || !os.SameFile(info, current) || current.Size() != info.Size() {
		f.Close()
		return nil, nil, errAgreementFile
	}
	return f, info, nil
}

func runAgreement(flags *flag.FlagSet, args []string, out *json.Encoder) error {
	flags.SetOutput(io.Discard)
	name := flags.String("frame", "", "private frozen sampling frame JSON")
	var files [3]string
	var digest string
	if flags.Name() == "agreement-score" {
		flags.StringVar(&digest, "sha256", "", "externally registered frame SHA-256")
		for i, flagName := range []string{"review-1", "review-2", "review-3"} {
			flags.StringVar(&files[i], flagName, "", "independent reviewer JSONL, with omissions retained")
		}
	}
	if err := parseFlags(flags, args); err != nil || *name == "" || flags.Name() == "agreement-score" && digest == "" {
		return errors.New("invalid agreement options, see eval/study/agreements.md")
	}
	used := map[string]bool{}
	for i := 0; i < len(args); i++ {
		k, _, inline := strings.Cut(strings.TrimLeft(args[i], "-"), "=")
		if k == "" || used[k] {
			return errors.New("ambiguous agreement option")
		}
		used[k] = true
		if !inline {
			i++
		}
	}
	f, info, err := agreementFile(*name, ".json", study.MaxAgreementFrameBytes)
	if err != nil {
		return err
	}
	defer f.Close()
	plan, err := study.FreezeAgreement(f)
	if err != nil {
		return err
	}
	if flags.Name() == "agreement-freeze" {
		return out.Encode(plan.Packet())
	}
	previous := []os.FileInfo{info}
	var reviews [3]io.Reader
	for index, path := range files {
		file, metadata, err := agreementFile(path, ".jsonl", study.MaxAgreementReviewBytes)
		if err != nil {
			return err
		}
		defer file.Close()
		for _, old := range previous {
			if os.SameFile(old, metadata) {
				return errAgreementFile
			}
		}
		previous = append(previous, metadata)
		reviews[index] = file
	}
	report, err := plan.ScoreAgreement(digest, reviews)
	if err != nil {
		return err
	}
	return out.Encode(report)
}
