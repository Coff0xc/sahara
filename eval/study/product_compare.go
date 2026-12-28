package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/study"
)

func runProductComparison(flags *flag.FlagSet, args []string, out *json.Encoder) error {
	var dir, expected, fixture string
	analystInputFlag(flags, &dir, "input", "private study directory with plan, truth, register, responses and proofs")
	analystInputFlag(flags, &expected, "plan-sha256", "independently pinned preregistration digest")
	analystInputFlag(flags, &fixture, "write-fixture", "new private rehearsal directory with two synthetic products")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if fixture != "" {
		if dir != "" || expected != "" {
			return errors.New("choose either synthetic rehearsal or a registered comparison")
		}
		if err := privatefile.Mkdir(fixture); err != nil {
			return err
		}
		if err := privatefile.Mkdir(filepath.Join(fixture, "proofs")); err != nil {
			return err
		}
		docs, proofs := study.ProductRehearsal()
		for name, raw := range docs {
			if err := privatefile.WriteExclusive(filepath.Join(fixture, name), raw); err != nil {
				return err
			}
		}
		for name, raw := range proofs {
			if err := privatefile.WriteExclusive(filepath.Join(fixture, "proofs", name), raw); err != nil {
				return err
			}
		}
		dir = fixture
		expected = fmt.Sprintf("%x", sha256.Sum256(docs["plan.json"]))
	}
	if dir == "" || expected == "" || privatefile.CheckDirectory(dir) != nil || privatefile.CheckDirectory(filepath.Join(dir, "proofs")) != nil {
		return errors.New("private study directory and pinned plan digest required")
	}
	docs := map[string][]byte{}
	for _, name := range []string{"plan", "truth", "register", "responses"} {
		f, err := storage.OpenPrivate(filepath.Join(dir, name+".json"))
		if err != nil {
			return errors.New("private study input unavailable")
		}
		raw, err := io.ReadAll(io.LimitReader(f, study.BehaviorMaxBytes+1))
		if closeErr := f.Close(); err != nil || closeErr != nil || len(raw) > study.BehaviorMaxBytes {
			return errors.New("invalid comparison input size")
		}
		docs[name] = raw
	}
	root, err := os.OpenRoot(filepath.Join(dir, "proofs"))
	if err != nil {
		return err
	}
	defer root.Close()
	report, err := study.CompareProducts(docs["plan"], docs["truth"], docs["register"], docs["responses"], expected, benchmarkProofCheck(root))
	if err != nil {
		return err
	}
	return out.Encode(report)
}
