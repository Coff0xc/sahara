package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/updates"
)

const (
	proofMaxAge   = 24 * time.Hour
	proofMaxBytes = 32 << 10
)

var (
	errProofArgs    = errors.New("site-access-proof requires keygen, issue or verify with distinct fixed local inputs; see site-access-proof --help")
	errProofPath    = errors.New("use private local directories outside managed state; separate signing key, trusted public key, proof and backup materials")
	errProofTrust   = errors.New("untrusted or mismatched Ed25519 access signing key; verify the independent public key pin")
	errProofOutput  = errors.New("cannot persist and verify new proof material; preserve any partial files separately and retry with new names")
	errProofReceipt = errors.New("signed access record or independent latest receipt is invalid, stale, inconsistent or missing")
	errProofTime    = errors.New("signed access record outside its limited time window; do not use for recovery")
	errProofChanged = errors.New("a rollback risk was recorded at issuance; keep the site isolated")
)

const proofUsage = `sahara site-access-proof keygen --signing-key NEW.access.key --trust NEW.access.pub
sahara site-access-proof issue --current DIR --archive FILE.tar.age --key FILE.key --trust FILE.access.pub --trust-sha256 HEX --signing-key FILE.access.key --sequence N [--ttl 1h] --output NEW.access.json
sahara site-access-proof verify --restored DIR --archive FILE.tar.age --key FILE.key --trust FILE.access.pub --trust-sha256 HEX --proof FILE.access.json --latest-sequence N --proof-sha256 HEX [--sensor-https-receipt HEX]`

type proofInput struct {
	accessInput
	op, trust, pin, signing, file, receipt string
	sequence                               uint64
	ttl                                    time.Duration
}

func runSiteAccessProof(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errProofArgs
	}
	if args[0] == "--help" || args[0] == "-h" {
		_, err := fmt.Fprintln(stdout, proofUsage)
		return err
	}
	p := proofInput{op: args[0], ttl: time.Hour}
	fs := flag.NewFlagSet("site-access-proof", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	set := func(name string, to *string) {
		fs.Func(name, "private input", func(s string) error {
			if *to != "" || strings.TrimSpace(s) == "" {
				return errProofArgs
			}
			*to = s
			return nil
		})
	}
	set("trust", &p.trust)
	if p.op != "keygen" {
		set("archive", &p.archive)
		set("key", &p.key)
		set("trust-sha256", &p.pin)
	}
	var seq, ttl string
	switch p.op {
	case "keygen":
		set("signing-key", &p.signing)
	case "issue":
		set("current", &p.current)
		set("signing-key", &p.signing)
		set("output", &p.file)
		set("sequence", &seq)
		set("ttl", &ttl)
	case "verify":
		set("restored", &p.restored)
		set("sensor-https-receipt", &p.sensorReceipt)
		set("proof", &p.file)
		set("latest-sequence", &seq)
		set("proof-sha256", &p.receipt)
	default:
		return errProofArgs
	}
	if err := fs.Parse(args[1:]); errors.Is(err, flag.ErrHelp) {
		_, err = fmt.Fprintln(stderr, proofUsage)
		return err
	} else if err != nil || fs.NArg() != 0 || p.sensorReceipt != "" && !proofDigest(p.sensorReceipt) {
		return errProofArgs
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if p.op != "keygen" {
		n, err := strconv.ParseUint(seq, 10, 53)
		if err != nil || n == 0 || strconv.FormatUint(n, 10) != seq || !proofDigest(p.pin) || p.op == "verify" && !proofDigest(p.receipt) {
			return errProofArgs
		}
		p.sequence = n
	}
	if ttl != "" {
		d, err := time.ParseDuration(ttl)
		if err != nil || d < time.Minute || d > proofMaxAge || d%time.Second != 0 {
			return errProofArgs
		}
		p.ttl = d
	}
	if err := p.paths(); err != nil {
		return err
	}
	if p.op == "keygen" {
		return p.generate(stdout)
	}
	pub, err := p.public()
	if err != nil {
		return err
	}
	return p.observe(ctx, pub, stdout)
}

func (p *proofInput) paths() error {
	var err error
	var parents []string
	add := func(path *string, suffix string, create bool) bool {
		if !strings.HasSuffix(*path, suffix) {
			return false
		}
		resolved, e := fleetAdminPath(*path, create)
		if e != nil {
			return false
		}
		parent := filepath.Dir(resolved)
		for _, other := range parents {
			if snapshotUnder(other, parent) || snapshotUnder(parent, other) {
				return false
			}
		}
		parents = append(parents, parent)
		*path = resolved
		return true
	}
	if !add(&p.trust, ".access.pub", p.op == "keygen") || p.op != "verify" && !add(&p.signing, ".access.key", p.op == "keygen") {
		return errProofPath
	}
	if p.op == "keygen" {
		return nil
	}
	if !add(&p.file, ".access.json", p.op == "issue") || !strings.HasSuffix(p.key, ".key") || strings.HasSuffix(p.key, ".access.key") || !strings.HasSuffix(p.archive, ".tar.age") {
		return errProofPath
	}
	root := &p.restored
	if p.op == "issue" {
		root = &p.current
	}
	if strings.TrimSpace(*root) == "" {
		return errProofArgs
	}
	*root, err = storage.CanonicalDirectory(*root)
	if err != nil {
		return errProofPath
	}
	for _, input := range []*string{&p.archive, &p.key} {
		*input, err = fleetAdminPath(*input, false)
		if err != nil {
			return errProofPath
		}
		for _, other := range parents {
			parent := filepath.Dir(*input)
			if snapshotUnder(parent, other) || snapshotUnder(other, parent) || snapshotUnder(*root, other) || snapshotUnder(other, *root) {
				return errProofPath
			}
		}
	}
	return nil
}

func writeProofFile(path string, raw []byte) error {
	if privatefile.WriteExclusive(path, raw) != nil || syncUpdateDir(filepath.Dir(path)) != nil {
		return errProofOutput
	}
	check, err := readUpdateFile(path, int64(len(raw)))
	defer clear(check)
	if err != nil || !bytes.Equal(raw, check) {
		return errProofOutput
	}
	return nil
}

func (p proofInput) generate(w io.Writer) error {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return errProofTrust
	}
	defer clear(key)
	secret, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return errProofTrust
	}
	defer clear(secret)
	public, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return errProofTrust
	}
	if err := writeProofFile(p.signing, secret); err != nil {
		return err
	}
	if err := writeProofFile(p.trust, public); err != nil {
		return err
	}
	return json.NewEncoder(w).Encode(map[string]string{"action": "keygen", "trust_sha256": updates.Digest(public)})
}

func (p proofInput) public() (ed25519.PublicKey, error) {
	raw, err := readUpdateFile(p.trust, 512)
	if err != nil || updates.Digest(raw) != p.pin {
		return nil, errProofTrust
	}
	parsed, err := x509.ParsePKIXPublicKey(raw)
	pub, ok := parsed.(ed25519.PublicKey)
	if err != nil || !ok || len(pub) != ed25519.PublicKeySize {
		return nil, errProofTrust
	}
	canonical, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil || !bytes.Equal(canonical, raw) {
		return nil, errProofTrust
	}
	return pub, nil
}

func (p proofInput) private(pub ed25519.PublicKey) (ed25519.PrivateKey, error) {
	raw, err := readUpdateFile(p.signing, 512)
	if err != nil {
		return nil, errProofTrust
	}
	defer clear(raw)
	parsed, err := x509.ParsePKCS8PrivateKey(raw)
	key, ok := parsed.(ed25519.PrivateKey)
	if err != nil || !ok || len(key) != ed25519.PrivateKeySize || !key.Public().(ed25519.PublicKey).Equal(pub) {
		clear(key)
		return nil, errProofTrust
	}
	canonical, err := x509.MarshalPKCS8PrivateKey(key)
	defer clear(canonical)
	if err != nil || !bytes.Equal(canonical, raw) {
		clear(key)
		return nil, errProofTrust
	}
	return key, nil
}
