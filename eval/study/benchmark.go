package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"

	"github.com/Coff0xc/sahara/internal/study"
)

func runBenchmarkCatalog(flags *flag.FlagSet, args []string, output *json.Encoder) error {
	catalogFile := flags.String("catalog", "", "offline benchmark task catalog")
	proofDir := flags.String("proof-dir", "", "private directory of proof manifests named by SHA-256")
	requireTarget := flags.Bool("require-target", false, "fail until 200 distinct definitions have complete metadata")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *catalogFile == "" {
		return errors.New("a readable benchmark catalog is required")
	}
	file, err := os.Open(*catalogFile)
	if err != nil {
		return err
	}
	defer file.Close()
	catalog, err := study.ReadJSON[study.BenchmarkCatalog](file, 16<<20)
	if err != nil {
		return err
	}
	var verify func(string) (bool, error)
	if *proofDir != "" {
		root, err := os.OpenRoot(*proofDir)
		if err != nil {
			return err
		}
		defer root.Close()
		verify = benchmarkProofCheck(root)
	}
	report, err := study.AuditBenchmarkCatalog(catalog, verify)
	if err != nil {
		return err
	}
	if err := output.Encode(report); err != nil {
		return err
	}
	if *requireTarget && report.Status != "catalog_target_met" {
		return errors.New("benchmark catalog target remains outstanding")
	}
	return nil
}

func benchmarkProofCheck(root *os.Root) func(string) (bool, error) {
	const maxProof = 16 << 20
	remaining := int64(512 << 20)
	checked := make(map[string]bool)
	return func(expected string) (bool, error) {
		if present, seen := checked[expected]; seen {
			return present, nil
		}
		info, err := root.Lstat(expected)
		if errors.Is(err, os.ErrNotExist) {
			checked[expected] = false
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > min(maxProof, remaining) {
			return false, errors.New("proof must be a bounded regular manifest")
		}
		file, err := root.Open(expected)
		if err != nil {
			return false, err
		}
		defer file.Close()
		opened, err := file.Stat()
		if err != nil || !os.SameFile(info, opened) {
			return false, errors.New("proof changed during verification")
		}
		digest := sha256.New()
		size, err := io.Copy(digest, io.LimitReader(file, info.Size()+1))
		if err != nil {
			return false, err
		}
		if size != info.Size() || hex.EncodeToString(digest.Sum(nil)) != expected {
			return false, errors.New("proof digest mismatch")
		}
		remaining -= size
		checked[expected] = true
		return true, nil
	}
}
