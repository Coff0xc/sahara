package regional

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/google/uuid"
)

func regionalReviewEvidence(t *testing.T, dir string) (TakeoverReview, TakeoverTrust) {
	t.Helper()
	ctx := t.Context()
	scope, _ := syntheticCommit()
	ledger, err := Open(ctx, sqliteDB(t), SQLite)
	if err != nil {
		t.Fatal(err)
	}
	c, err := ledger.Enroll(ctx, scope, ownerA, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	source := boundLedger(t, ledger, c.Writer)
	current, err := ledger.Snapshot(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	cut, err := source.Freeze(ctx, current, ownerB, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	digest, err := FrozenCutDigest(cut)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	publicA, keyA, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	publicB, keyB, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	trust := TakeoverTrust{ReviewID: uuid.NewString(), CutSHA256: digest, FrozenAt: now - 30, SourceKey: publicA, CandidateKey: publicB,
		SourceFaultDomainSHA256: strings.Repeat("1", 64), CandidateFaultDomainSHA256: strings.Repeat("2", 64)}
	observation := TakeoverObservation{Format: TakeoverObservationFormat, ReviewID: trust.ReviewID, Role: TakeoverSourceFenced, Placement: ownerA,
		FaultDomainSHA256: trust.SourceFaultDomainSHA256, ObservedAt: now - 20, ValidUntil: now + 120, EvidenceSHA256: strings.Repeat("3", 64), WritesDisabled: true, Cut: cut}
	candidate := observation
	candidate.Role, candidate.Placement, candidate.FaultDomainSHA256, candidate.EvidenceSHA256 = TakeoverCandidateReadOnly, ownerB, trust.CandidateFaultDomainSHA256, strings.Repeat("4", 64)
	sign := func(o TakeoverObservation, key ed25519.PrivateKey) SignedTakeoverObservation {
		message, err := o.SigningBytes()
		if err != nil {
			t.Fatal(err)
		}
		return SignedTakeoverObservation{Observation: o, Signature: hex.EncodeToString(ed25519.Sign(key, message))}
	}
	raw, err := json.Marshal(trust)
	if err != nil || privatefile.WriteExclusive(filepath.Join(dir, trust.ReviewID+".json"), raw) != nil {
		t.Fatal("trust")
	}
	return TakeoverReview{Source: sign(observation, keyA), Candidate: sign(candidate, keyB)}, trust
}

func TestRegionalReviewAuthority(t *testing.T) {
	for _, backend := range []Backend{SQLite, Postgres} {
		label := "SQLite"
		if backend == Postgres {
			label = "PostgreSQL"
		}
		t.Run(label, func(t *testing.T) {
			root, err := privatefile.MkdirTemp(t.TempDir(), "review-")
			if err != nil {
				t.Fatal(err)
			}
			input, trust := regionalReviewEvidence(t, root)
			c := ReviewConfig{ReviewIdentity: ReviewIdentity{Format: ReviewAuthorityFormat, ID: uuid.NewString(), Backend: backend, Scope: input.Source.Observation.Cut.Control.Scope}, TrustDir: root}
			if backend == SQLite {
				c.SQLitePath = filepath.Join(root, "authority.db")
			} else {
				db := postgresDB(t)
				port, err := strconv.ParseUint(os.Getenv("SAHARA_TEST_PG_PORT"), 10, 16)
				if err != nil {
					t.Fatal(err)
				}
				schema := "sahara_review_" + strings.ReplaceAll(uuid.NewString(), "-", "")
				if _, err := db.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
					t.Fatal(err)
				}
				c.Postgres = &ReviewPostgres{Port: uint16(port), User: "sahara_lab", Database: "postgres", Password: os.Getenv("SAHARA_TEST_PG_PASSWORD"), Schema: schema}
			}
			ctx := t.Context()
			key := []byte(strings.Repeat("k", 48))
			if a, err := OpenReviewAuthority(ctx, c, key, false); err == nil {
				a.Close()
				t.Fatal("uninitialized authority opened")
			}
			a, err := OpenReviewAuthority(ctx, c, key, true)
			if err != nil {
				t.Fatal("initialize", err)
			}
			genesis, err := a.Checkpoint(ctx)
			if err != nil || genesis.Sequence != 0 {
				t.Fatal(genesis, err)
			}
			var earlier ReviewConfig
			if backend == SQLite {
				earlier = c
				earlier.SQLitePath = filepath.Join(root, "earlier-generation.db")
				data, err := os.ReadFile(c.SQLitePath)
				if err != nil || privatefile.WriteExclusive(earlier.SQLitePath, data) != nil {
					t.Fatal("earlier isolated checkpoint")
				}
			}
			held, err := a.begin(ctx, false)
			if err != nil {
				t.Fatal(err)
			}
			if err := a.lockMeta(ctx, held); err != nil {
				held.Rollback()
				t.Fatal(err)
			}
			if checked, err := VerifyReviewAuthority(ctx, c, key, genesis.Head); err != nil || checked != genesis {
				held.Rollback()
				t.Fatal("independent read blocked by writer", err)
			}
			limited, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
			blocked, err := OpenReviewAuthority(limited, c, key, false)
			cancel()
			if held.Rollback() != nil || err == nil {
				if blocked != nil {
					blocked.Close()
				}
				t.Fatal("unavailable writer reported ready")
			}
			b, err := OpenReviewAuthority(ctx, c, key, false)
			if err != nil {
				a.Close()
				t.Fatal("second authority", err)
			}
			defer a.Close()
			defer b.Close()
			actor := ReviewActor{Operator: "fixture-approver", Revision: 1, Policy: strings.Repeat("9", 64)}
			accept := func(time.Time) error { return nil }
			if _, err := a.Record(ctx, trust.ReviewID, input, actor, func(time.Time) error { return ErrReviewDenied }); !errors.Is(err, ErrReviewDenied) {
				t.Fatal("denied grant", err)
			}
			checks := 0
			if _, err := a.Record(ctx, trust.ReviewID, input, actor, func(time.Time) error {
				checks++
				if checks == 2 {
					return ErrReviewDenied
				}
				return nil
			}); !errors.Is(err, ErrReviewDenied) || checks != 2 {
				t.Fatal("grant changed before commit", err)
			}
			if checkpoint, err := a.Checkpoint(ctx); err != nil || checkpoint != genesis {
				t.Fatal("refused commit left durable state", err)
			}
			bad := input
			bad.Candidate.Signature = strings.Repeat("0", 128)
			if _, err := a.Record(ctx, trust.ReviewID, bad, actor, accept); !errors.Is(err, ErrReviewDenied) {
				t.Fatal("invalid signature", err)
			}
			var group sync.WaitGroup
			type outcome struct {
				r   ReviewReceipt
				err error
			}
			results := make(chan outcome, 24)
			for i := range 24 {
				group.Add(1)
				go func(authority *ReviewAuthority) {
					defer group.Done()
					r, err := authority.Record(ctx, trust.ReviewID, input, actor, accept)
					results <- outcome{r, err}
				}([]*ReviewAuthority{a, b}[i%2])
			}
			group.Wait()
			close(results)
			var receipt ReviewReceipt
			for got := range results {
				if got.err != nil || got.r.Sequence != 1 || got.r.Report.FieldAuthorized || !got.r.Report.ReviewReady || receipt.ReviewID != "" && reviewJSON(got.r) != reviewJSON(receipt) {
					t.Fatal("24 retries", got.err)
				}
				receipt = got.r
			}
			if _, err := b.Record(ctx, trust.ReviewID, bad, actor, accept); !errors.Is(err, ErrConflict) {
				t.Fatal("same ID changed", err)
			}
			checkpoint, err := VerifyReviewAuthority(ctx, c, key, receipt.Head)
			if err != nil || checkpoint.Sequence != 1 || checkpoint.Head == genesis.Head {
				t.Fatal("durable checkpoint", checkpoint, err)
			}
			if _, err := VerifyReviewAuthority(ctx, c, key, genesis.Head); err == nil {
				t.Fatal("different independent checkpoint")
			}
			if verified, err := a.Checkpoint(ctx, genesis, checkpoint); err != nil || verified != checkpoint {
				t.Fatal("advanced authority must prove the confirmed prefix", err)
			}
			fork := checkpoint
			fork.Head = strings.Repeat("f", 64)
			if _, err := a.Record(ctx, trust.ReviewID, input, actor, accept, fork); !errors.Is(err, ErrReviewAuthority) {
				t.Fatal("confirmed fork accepted", err)
			}
			if _, err := a.Read(ctx, trust.ReviewID, fork); !errors.Is(err, ErrReviewAuthority) {
				t.Fatal("confirmed fork disclosed", err)
			}
			if backend == SQLite {
				if restored, err := VerifyReviewAuthority(ctx, earlier, key, genesis.Head); err != nil || restored != genesis {
					t.Fatal("older isolated authority must be internally valid", err)
				}
				if _, err := VerifyReviewAuthority(ctx, earlier, key, receipt.Head); err == nil {
					t.Fatal("old restored authority accepted as latest checkpoint")
				}
			}
			wrong := c
			wrong.ID = uuid.NewString()
			if _, err := VerifyReviewAuthority(ctx, wrong, key, ""); err == nil {
				t.Fatal("wrong authority ID")
			}
			if _, err := VerifyReviewAuthority(ctx, c, []byte(strings.Repeat("n", 48)), ""); err == nil {
				t.Fatal("wrong audit key")
			}
			restarted, err := OpenReviewAuthority(ctx, c, key, false)
			if err != nil {
				t.Fatal("restart", err)
			}
			defer restarted.Close()
			stored, err := restarted.Read(ctx, trust.ReviewID)
			if err != nil || reviewJSON(stored) != reviewJSON(receipt) {
				t.Fatal("restart receipt", err)
			}
			if _, err := restarted.db.ExecContext(ctx, `DELETE FROM regional_review_entries`); err != nil {
				t.Fatal("synthetic partial-restore fixture", err)
			}
			if _, err := VerifyReviewAuthority(ctx, c, key, receipt.Head); err == nil {
				t.Fatal("missing receipt accepted")
			}
			if _, err := a.Read(ctx, trust.ReviewID); err == nil {
				t.Fatal("partial restore visible as valid authority")
			}
		})
	}
}
