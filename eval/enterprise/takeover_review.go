package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"io"
	"strconv"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/regional"
)

// Require the exact schema as well as unique JSON keys. Case aliases, nulls
// and omitted required zero fields must not acquire meaning after decoding.
func decodeTakeoverInput(in io.Reader, record any) bool {
	raw, err := io.ReadAll(io.LimitReader(in, (1<<20)+1))
	if err != nil || enterprise.Decode(bytes.NewReader(raw), record) != nil {
		return false
	}
	var tree any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&tree) != nil {
		return false
	}
	actual, err := canonical.Marshal(tree)
	expected, expectedErr := canonical.Marshal(record)
	return err == nil && expectedErr == nil && bytes.Equal(actual, expected)
}

func takeoverPublicKey(s string) ed25519.PublicKey {
	if len(s) != 2*ed25519.PublicKeySize {
		return nil
	}
	key, err := hex.DecodeString(s)
	if err != nil || hex.EncodeToString(key) != s {
		return nil
	}
	return key
}

func runTakeoverReview(args []string, in io.Reader, out io.Writer, now time.Time) int {
	if len(args) == 1 && args[0] == "cut-digest" {
		var cut regional.Cut
		if !decodeTakeoverInput(in, &cut) {
			return 2
		}
		digest, err := regional.FrozenCutDigest(cut)
		if err != nil || json.NewEncoder(out).Encode(map[string]any{
			"format": "sahara-regional-frozen-cut-v1", "cut_sha256": digest, "field_authorized": false,
		}) != nil {
			return 2
		}
		return 0
	}
	if len(args) != 8 || args[0] != "verify" {
		return 2
	}
	frozenAt, err := strconv.ParseInt(args[3], 10, 64)
	if err != nil || strconv.FormatInt(frozenAt, 10) != args[3] {
		return 2
	}
	var review regional.TakeoverReview
	if !decodeTakeoverInput(in, &review) {
		return 2
	}
	trust := regional.TakeoverTrust{
		ReviewID: args[1], CutSHA256: args[2], FrozenAt: frozenAt, SourceKey: takeoverPublicKey(args[4]), CandidateKey: takeoverPublicKey(args[5]),
		SourceFaultDomainSHA256: args[6], CandidateFaultDomainSHA256: args[7],
	}
	report, err := regional.VerifyTakeoverReview(review, trust, now)
	if err != nil || json.NewEncoder(out).Encode(report) != nil {
		return 2
	}
	if !report.ReviewReady {
		return 1
	}
	return 0
}
