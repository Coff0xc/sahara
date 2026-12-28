package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"

	"filippo.io/age"
	"github.com/Coff0xc/sahara/internal/agentgateway"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

var (
	errAgentFlags   = errors.New("invalid agent-deadletter options; see agent-deadletter list|audit|archive|verify|resolve --help")
	errAgentLocal   = errors.New("current private registered agent state or review record unavailable")
	errAgentArchive = errors.New("verified private agent archive and separate key required")
	errAgentApprove = errors.New("local approval and exact verified archive selection required")
	errAgentRetry   = errors.New("回队未获确认。仅在中心校时后 10 分钟内复核，中心重启、身份变更或结果不确定时保留归档，不会自动重发")
)

type agentReviewOptions struct {
	op, state, after, item, archive, key, confirm, decision, approval string
	limit                                                             int
}

func runAgentDeadletter(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errAgentFlags
	}
	c := agentReviewOptions{op: args[0]}
	fs := flag.NewFlagSet("agent-deadletter "+c.op, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if c.op != "verify" {
		fs.StringVar(&c.state, "state-dir", "", "private registered standalone agent directory")
	}
	switch c.op {
	case "list", "audit":
		fs.StringVar(&c.after, "after", "", "opaque page cursor")
		fs.IntVar(&c.limit, "limit", 20, "page length (1..50)")
	case "archive", "verify", "resolve":
		fs.StringVar(&c.archive, "archive", "", "private *.agent.age outside state; new for archive")
		fs.StringVar(&c.key, "key", "", "independent private *.key from site-snapshot keygen")
		if c.op != "verify" {
			fs.StringVar(&c.item, "item", "", "single opaque reference from list")
		}
		if c.op == "resolve" {
			fs.StringVar(&c.confirm, "confirm-sha256", "", "verified encrypted archive SHA-256")
			fs.StringVar(&c.decision, "decision", "", "retire or requeue (requires live center confirmation within clock review window)")
			fs.StringVar(&c.approval, "approval-file", "", "private local *.token matching the separate agent approver")
		}
	default:
		return errAgentFlags
	}
	err := fs.Parse(args[1:])
	if errors.Is(err, flag.ErrHelp) {
		fs.SetOutput(stderr)
		fs.PrintDefaults()
		return nil
	}
	if err != nil || fs.NArg() != 0 || c.op != "verify" && c.state == "" || c.op == "resolve" && (c.decision != "requeue" && c.decision != "retire" || !proofDigest(c.confirm) || c.approval == "") {
		return errAgentFlags
	}
	// All flags have exactly one value. Reject a second selection instead
	// of silently letting the last --item or --decision override the first.
	seen := map[string]bool{}
	for i := 1; i < len(args); i++ {
		name, _, inline := strings.Cut(strings.TrimLeft(args[i], "-"), "=")
		if seen[name] || name == "" {
			return errAgentFlags
		}
		seen[name] = true
		if !inline {
			i++
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	result, err := c.run(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		for _, known := range []error{errAgentFlags, errAgentArchive, errAgentApprove, errAgentRetry, delivery.ErrQueueFull} {
			if errors.Is(err, known) {
				return known
			}
		}
		return errAgentLocal
	}
	return json.NewEncoder(stdout).Encode(result)
}

func agentReviewProfile(ctx context.Context, dir string) (config.Config, retentionInput, error) {
	profile, err := readRetentionInput(ctx, filepath.Join(dir, ".env"), 64<<10)
	if err != nil {
		return config.Config{}, retentionInput{}, errAgentLocal
	}
	cfg, err := config.LoadDirectory(dir)
	if err != nil || cfg.NodeID == "" || cfg.SensorID != cfg.NodeID+"-agent" || !cfg.AgentEnabled || cfg.RequireSecrets("agent") != nil || !profile.unchanged(ctx) {
		return config.Config{}, retentionInput{}, errAgentLocal
	}
	return cfg, profile, nil
}

func agentSharesSecret(cfg config.Config, candidate string) bool {
	for _, secret := range []string{cfg.PrivacyKey, cfg.EvidenceKey, strings.TrimSuffix(cfg.EvidenceKey, "="), cfg.AuditKey,
		cfg.AdminToken, cfg.SensorToken, cfg.CorrelationKey, cfg.PersonaSeed, cfg.LLMKey} {
		if candidate == secret {
			return true
		}
	}
	return false
}

func agentReviewFileUnchanged(path string, original os.FileInfo) bool {
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return false
	}
	info, err := f.Stat()
	return f.Close() == nil && err == nil && os.SameFile(original, info) &&
		original.Size() == info.Size() && original.ModTime().Equal(info.ModTime())
}

func (c agentReviewOptions) approved(cfg config.Config) bool {
	a := cfg.ApproverToken
	if len(a) < 32 || len(a) > 512 || strings.ContainsAny(a, " \t\r\n\x00") || agentSharesSecret(cfg, a) || !strings.HasSuffix(c.approval, ".token") {
		return false
	}
	file, err := snapshotPath(c.approval, false)
	if err != nil || snapshotUnder(c.state, file) {
		return false
	}
	f, err := storage.OpenPrivate(file)
	if err != nil {
		return false
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || before.Size() <= 0 || before.Size() > 514 {
		return false
	}
	b, err := io.ReadAll(io.LimitReader(f, 515))
	defer clear(b)
	return err == nil && int64(len(b)) == before.Size() && agentReviewFileUnchanged(file, before) &&
		hmac.Equal(bytes.TrimSuffix(bytes.TrimSuffix(b, []byte("\n")), []byte("\r")), []byte(a))
}

func openLocalAgentReview(ctx context.Context, cfg config.Config, readOnly bool) (*delivery.AgentOutbox, error) {
	path := filepath.Join(cfg.StateDir, "agent-outbox.db")
	file, err := storage.OpenPrivate(path)
	if err != nil {
		return nil, errAgentLocal
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		return nil, errAgentLocal
	}
	queue, err := delivery.OpenAgentReview(ctx, cfg, readOnly)
	if err != nil {
		return nil, err
	}
	current, err := storage.OpenPrivate(path)
	if err != nil {
		queue.Close()
		return nil, errAgentLocal
	}
	info, err := current.Stat()
	if current.Close() != nil || err != nil || !os.SameFile(before, info) {
		queue.Close()
		return nil, errAgentLocal
	}
	return queue, nil
}

func (c agentReviewOptions) run(ctx context.Context) (any, error) {
	var cfg config.Config
	var profile retentionInput
	var queue *delivery.AgentOutbox
	var err error
	if c.op != "verify" {
		c.state, err = storage.CanonicalDirectory(c.state)
		if err != nil || !separateUpdateRoot(c.state) || !outsideFleetLayout(c.state) {
			return nil, errAgentLocal
		}
		if _, err := os.Lstat(filepath.Join(c.state, "site.json")); !errors.Is(err, os.ErrNotExist) {
			return nil, errAgentLocal
		}
		release, err := holdSiteAccess("", c.state)
		if err != nil {
			return nil, errAgentLocal
		}
		defer release()
		cfg, profile, err = agentReviewProfile(ctx, c.state)
		if err != nil {
			return nil, err
		}
		if c.op == "list" || c.op == "audit" {
			queue, err = openLocalAgentReview(ctx, cfg, true)
			if err != nil {
				return nil, err
			}
			defer queue.Close()
			if !profile.unchanged(ctx) {
				return nil, errAgentLocal
			}
			if c.op == "list" {
				return queue.ListDead(ctx, c.after, c.limit)
			}
			return queue.ListAgentReviews(ctx, c.after, c.limit)
		}
		if c.op == "resolve" && !c.approved(cfg) {
			return nil, errAgentApprove
		}
	}
	if !strings.HasSuffix(c.key, ".key") || !strings.HasSuffix(c.archive, ".agent.age") {
		return nil, errAgentArchive
	}
	key, err := snapshotPath(c.key, false)
	if err != nil || c.state != "" && snapshotUnder(c.state, key) {
		return nil, errAgentArchive
	}
	archive, err := snapshotPath(c.archive, c.op == "archive")
	if err != nil || c.state != "" && snapshotUnder(c.state, archive) {
		return nil, errAgentArchive
	}
	pass, err := snapshotPassphrase(key)
	if err != nil || pass == cfg.ApproverToken || agentSharesSecret(cfg, pass) {
		return nil, errAgentArchive
	}
	var original []byte
	if c.op == "archive" {
		if !profile.unchanged(ctx) {
			return nil, errAgentLocal
		}
		queue, err = openLocalAgentReview(ctx, cfg, false)
		if err != nil {
			return nil, err
		}
		defer queue.Close()
		original, err = queue.ArchiveOriginal(ctx, c.item)
		if err != nil {
			return nil, err
		}
		defer clear(original)
		if err = writeDeadArchive(ctx, archive, pass, original); err != nil {
			return nil, errAgentArchive
		}
	}
	raw, digest, err := readDeadArchive(archive, pass)
	if err != nil {
		return nil, errAgentArchive
	}
	defer clear(raw)
	ref, err := delivery.VerifyDeadOriginal(raw)
	if err != nil || c.op != "verify" && c.item != ref || c.op == "archive" && !bytes.Equal(original, raw) {
		return nil, errAgentArchive
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	var encrypted retentionInput
	if c.op != "verify" {
		encrypted, err = readRetentionInput(ctx, archive, delivery.DeadArchiveLimit+16384)
		if err != nil || digest != encrypted.hash {
			return nil, errAgentArchive
		}
	}
	status := "verified"
	if c.op == "archive" {
		if !profile.unchanged(ctx) || !encrypted.unchanged(ctx) {
			return nil, errAgentLocal
		}
		if err = queue.RecordAgentArchive(ctx, ref, digest); err != nil {
			return nil, err
		}
		status = "archived"
	}
	if c.op == "resolve" {
		if c.confirm != digest {
			return nil, errAgentApprove
		}
		unchanged := func(ctx context.Context) bool {
			return profile.unchanged(ctx) && encrypted.unchanged(ctx) && c.approved(cfg)
		}
		if !unchanged(ctx) {
			return nil, errAgentApprove
		}
		queue, err = openLocalAgentReview(ctx, cfg, false)
		if err != nil {
			return nil, err
		}
		defer queue.Close()
		if !unchanged(ctx) {
			return nil, errAgentApprove
		}
		check := func(ctx context.Context, id string, observed float64) error {
			if !unchanged(ctx) || agentgateway.ReviewPreflight(ctx, cfg, id, observed) != nil || !unchanged(ctx) {
				return errAgentRetry
			}
			return nil
		}
		if err = queue.ResolveDead(ctx, ref, digest, c.decision, raw, check); err != nil {
			if errors.Is(err, delivery.ErrDeadRetry) {
				return nil, errAgentRetry
			}
			return nil, err
		}
		status = map[string]string{"retire": "retired", "requeue": "requeued"}[c.decision]
	}
	return map[string]any{"status": status, "ref": ref, "archive_sha256": digest}, nil
}

func writeDeadArchive(ctx context.Context, name, pass string, raw []byte) error {
	if free, err := storage.Available(filepath.Dir(name)); err != nil || free < 64<<20+int64(len(raw)) {
		return errAgentArchive
	}
	recipient, err := age.NewScryptRecipient(pass)
	if err != nil {
		return errAgentArchive
	}
	recipient.SetWorkFactor(snapshotWorkFactor)
	var out bytes.Buffer
	w, err := age.Encrypt(&out, recipient)
	if err != nil {
		return errAgentArchive
	}
	if n, err := w.Write(raw); err != nil || n != len(raw) || w.Close() != nil || ctx.Err() != nil {
		return errAgentArchive
	}
	if err := privatefile.WriteExclusive(name, out.Bytes()); err != nil {
		return err
	}
	return syncUpdateDir(filepath.Dir(name))
}

func readDeadArchive(name, pass string) ([]byte, string, error) {
	f, err := storage.OpenPrivate(name)
	if err != nil {
		return nil, "", errAgentArchive
	}
	defer f.Close()
	const limit = delivery.DeadArchiveLimit + 16384
	before, err := f.Stat()
	if err != nil || before.Size() <= 0 || before.Size() > limit {
		return nil, "", errAgentArchive
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(b)) != before.Size() || !agentReviewFileUnchanged(name, before) {
		return nil, "", errAgentArchive
	}
	identity, err := age.NewScryptIdentity(pass)
	if err != nil {
		return nil, "", errAgentArchive
	}
	identity.SetMaxWorkFactor(snapshotWorkFactor)
	reader, err := age.Decrypt(bytes.NewReader(b), identity)
	if err != nil {
		return nil, "", errAgentArchive
	}
	raw, err := io.ReadAll(io.LimitReader(reader, delivery.DeadArchiveLimit+1))
	if err != nil || len(raw) > delivery.DeadArchiveLimit || !agentReviewFileUnchanged(name, before) {
		clear(raw)
		return nil, "", errAgentArchive
	}
	digest := sha256.Sum256(b)
	return raw, hex.EncodeToString(digest[:]), nil
}
