package control

import (
	"crypto/ed25519"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/regional"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestRegionalRecoveryReviewControl(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { testRegionalRecoveryReviewControl(t, regional.SQLite, nil, nil) })
	t.Run("PostgreSQL", func(t *testing.T) {
		portText, password := os.Getenv("SAHARA_TEST_PG_PORT"), os.Getenv("SAHARA_TEST_PG_PASSWORD")
		if portText == "" && password == "" {
			t.Skip("requires disposable PostgreSQL launcher")
		}
		port, err := strconv.ParseUint(portText, 10, 16)
		if err != nil || port < 1024 || len(password) < 20 {
			t.Fatal("invalid disposable test configuration")
		}
		cfg, err := pgx.ParseConfig("host=127.0.0.1 user=sahara_lab dbname=postgres sslmode=disable connect_timeout=5")
		if err != nil {
			t.Fatal("test driver")
		}
		cfg.Port, cfg.Password, cfg.Fallbacks = uint16(port), password, nil
		admin := stdlib.OpenDB(*cfg)
		defer admin.Close()
		schema := "sahara_review_" + strings.ReplaceAll(uuid.NewString(), "-", "")
		earlier := "sahara_review_" + strings.ReplaceAll(uuid.NewString(), "-", "")
		for _, name := range []string{schema, earlier} {
			if _, err := admin.ExecContext(t.Context(), "CREATE SCHEMA "+name); err != nil {
				t.Fatal("test schema creation")
			}
		}
		primary := regional.ReviewPostgres{Port: uint16(port), Database: "postgres", User: "sahara_lab", Password: password, Schema: schema}
		older := primary
		older.Schema = earlier
		testRegionalRecoveryReviewControl(t, regional.Postgres, &primary, &older)
	})
}

func testRegionalRecoveryReviewControl(t *testing.T, backend regional.Backend, postgres, olderPostgres *regional.ReviewPostgres) {
	t.Helper()
	ctx := t.Context()
	f, policy := policyFixture(t)
	approverKey := provisionTestOperator(t, f, operator.Approver)
	auditorKey := provisionTestOperator(t, f, operator.Auditor)
	root, err := privatefile.MkdirTemp(t.TempDir(), "regional-review-")
	if err != nil {
		t.Fatal(err)
	}
	scope := enterprise.EventScope{Binding: policy.Binding, Lineage: "recovery-a"}
	config := regional.ReviewConfig{
		ReviewIdentity: regional.ReviewIdentity{Format: regional.ReviewAuthorityFormat, ID: uuid.NewString(), Backend: backend, Scope: scope},
		TrustDir:       root, Postgres: postgres,
	}
	if backend == regional.SQLite {
		config.SQLitePath = filepath.Join(root, "authority.db")
	}
	write := func(path string, content any) {
		t.Helper()
		data, err := json.Marshal(content)
		if err != nil || privatefile.WriteExclusive(path, data) != nil {
			t.Fatal("private test document")
		}
	}
	configPath := filepath.Join(root, "authority.json")
	write(configPath, config)
	if err := f.server.Close(); err != nil {
		t.Fatal(err)
	}
	f.config.RegionalReviewConfig = configPath
	if uninitialized, err := New(ctx, f.config); err == nil {
		uninitialized.Close()
		t.Fatal("normal center initialized unapproved authority")
	}
	if backend == regional.SQLite {
		if _, err := os.Stat(config.SQLitePath); !os.IsNotExist(err) {
			t.Fatal("normal startup created authority file")
		}
	}
	authority, err := regional.OpenReviewAuthority(ctx, config, []byte(f.config.AuditKey), true)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := authority.Checkpoint(ctx)
	if err != nil || initial.Sequence != 0 || authority.Close() != nil {
		t.Fatal("initial authority checkpoint", err)
	}
	earlier := config
	if backend == regional.SQLite {
		earlier.SQLitePath = filepath.Join(root, "earlier-backup.db")
		data, err := os.ReadFile(config.SQLitePath)
		if err != nil || privatefile.WriteExclusive(earlier.SQLitePath, data) != nil {
			t.Fatal("earlier isolated backup")
		}
	} else {
		earlier.Postgres = olderPostgres
		older, err := regional.OpenReviewAuthority(ctx, earlier, []byte(f.config.AuditKey), true)
		if err != nil {
			t.Fatal("earlier isolated schema", err)
		}
		checkpoint, err := older.Checkpoint(ctx)
		if err != nil || checkpoint != initial || older.Close() != nil {
			t.Fatal("earlier coherent authority", err)
		}
	}
	earlierConfigPath := filepath.Join(root, "earlier.json")
	write(earlierConfigPath, earlier)
	wrongConfig := config
	wrongConfig.ID = uuid.NewString()
	wrongConfigPath := filepath.Join(root, "unrelated-id.json")
	write(wrongConfigPath, wrongConfig)

	// Obtain the actual frozen cut from a separate synthetic regional ledger.
	// The control review endpoint has no route to mutate this ledger.
	shadow, err := sql.Open("sqlite", filepath.Join(root, "frozen.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer shadow.Close()
	ledger, err := regional.Open(ctx, shadow, regional.SQLite)
	if err != nil {
		t.Fatal(err)
	}
	ownerA, ownerB := uuid.NewString(), uuid.NewString()
	control, err := ledger.Enroll(ctx, scope, ownerA, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	writer, err := ledger.WithWriter(control.Writer)
	if err != nil {
		t.Fatal(err)
	}
	current, err := ledger.Snapshot(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	cut, err := writer.Freeze(ctx, current, ownerB, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	digest, err := regional.FrozenCutDigest(cut)
	if err != nil {
		t.Fatal(err)
	}
	pubA, keyA, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pubB, keyB, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	trust := regional.TakeoverTrust{ReviewID: uuid.NewString(), CutSHA256: digest, FrozenAt: now - 30, SourceKey: pubA, CandidateKey: pubB,
		SourceFaultDomainSHA256: strings.Repeat("1", 64), CandidateFaultDomainSHA256: strings.Repeat("2", 64)}
	write(filepath.Join(root, trust.ReviewID+".json"), trust)
	observation := regional.TakeoverObservation{Format: regional.TakeoverObservationFormat, ReviewID: trust.ReviewID, Role: regional.TakeoverSourceFenced, Placement: ownerA,
		FaultDomainSHA256: trust.SourceFaultDomainSHA256, ObservedAt: now - 20, ValidUntil: now + 120, EvidenceSHA256: strings.Repeat("3", 64), WritesDisabled: true, Cut: cut}
	candidate := observation
	candidate.Role, candidate.Placement, candidate.FaultDomainSHA256, candidate.EvidenceSHA256 = regional.TakeoverCandidateReadOnly, ownerB, trust.CandidateFaultDomainSHA256, strings.Repeat("4", 64)
	sign := func(o regional.TakeoverObservation, key ed25519.PrivateKey) regional.SignedTakeoverObservation {
		message, err := o.SigningBytes()
		if err != nil {
			t.Fatal(err)
		}
		return regional.SignedTakeoverObservation{Observation: o, Signature: hex.EncodeToString(ed25519.Sign(key, message))}
	}
	input := regional.TakeoverReview{Source: sign(observation, keyA), Candidate: sign(candidate, keyB)}
	path := "/api/v1/enterprise/recovery-reviews/" + trust.ReviewID
	reopened, err := New(ctx, f.config)
	if err != nil {
		t.Fatal("normal startup", err)
	}
	f.server = reopened
	defer reopened.Close()
	if anchor, err := reopened.Store.RegionalReviewAnchor(ctx); err != nil || anchor == nil || *anchor != localReviewAnchor(initial) {
		t.Fatal("startup did not durably register independent prefix", err)
	}
	approver := loginTestOperator(t, f, approverKey)
	auditor := loginTestOperator(t, f, auditorKey)
	if got := f.request(t, "PUT", path, approver, input); got.Code != 403 {
		t.Fatal("implicit recovery grant", got.Code)
	}
	for i := range policy.Grants {
		if policy.Grants[i].Role == operator.Approver {
			policy.Grants[i].Permissions = append(policy.Grants[i].Permissions, scopedPermission(regionalReviewWrite))
		}
	}
	installSitePolicy(t, f, policy)
	if got := f.request(t, "PUT", path, auditor, input); got.Code != 403 {
		t.Fatal("wrong named role", got.Code)
	}
	if got := f.request(t, "GET", path, approver, nil); got.Code != 404 {
		t.Fatal("missing receipt", got.Code)
	}
	bad := input
	bad.Candidate.Signature = strings.Repeat("0", 128)
	if got := f.request(t, "PUT", path, approver, bad); got.Code != 422 {
		t.Fatal("bad signature", got.Code, got.Body)
	}
	if checkpoint, err := regional.VerifyReviewAuthority(ctx, config, []byte(f.config.AuditKey), initial.Head); err != nil || checkpoint.Sequence != 0 {
		t.Fatal("refused submissions changed authority", err)
	}
	// Fail only the local confirmation append after the genuine regional
	// transaction committed. Neither a lost PUT nor an unconfirmed GET may
	// return an acknowledgement before the local signed receipt exists.
	if _, err := reopened.Store.DB.ExecContext(ctx, `CREATE TRIGGER fail_region_confirmation BEFORE INSERT ON audit
 WHEN NEW.action='regional_review_checkpoint_confirmed' BEGIN SELECT RAISE(ABORT,'synthetic confirmation failure'); END`); err != nil {
		t.Fatal(err)
	}
	if failed := f.request(t, "PUT", path, approver, input); failed.Code != 503 {
		t.Fatal("unconfirmed regional commit", failed.Code, failed.Body)
	}
	committed, err := reopened.regionalReview.Read(ctx, trust.ReviewID, initial)
	if err != nil || committed.Sequence != 1 {
		t.Fatal("regional commit not retained for recovery", err)
	}
	if anchor, err := reopened.Store.RegionalReviewAnchor(ctx); err != nil || anchor == nil || *anchor != localReviewAnchor(initial) {
		t.Fatal("failed local append advanced the acknowledgement", err)
	}
	if failed := f.request(t, "GET", path, approver, nil); failed.Code != 503 {
		t.Fatal("unconfirmed review disclosed as successful", failed.Code)
	}
	if _, err := reopened.Store.DB.ExecContext(ctx, `DROP TRIGGER fail_region_confirmation`); err != nil {
		t.Fatal(err)
	}
	got := f.request(t, "GET", path, approver, nil)
	var receipt regional.ReviewReceipt
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &receipt) != nil || !receipt.Report.ReviewReady || receipt.Report.FieldAuthorized || receipt.Sequence != 1 || receipt.Actor.Operator != "test-approver" || receipt.Head != committed.Head || receipt.AcceptedAt != committed.AcceptedAt {
		t.Fatal("regional receipt", got.Code, got.Body)
	}
	if retry := f.request(t, "PUT", path, approver, input); retry.Code != 200 || retry.Body.String() != got.Body.String() {
		t.Fatal("idempotent retry", retry.Code)
	}
	if changed := f.request(t, "PUT", path, approver, bad); changed.Code != 409 {
		t.Fatal("same ID different content", changed.Code)
	}
	if read := f.request(t, "GET", path, approver, nil); read.Code != 200 || read.Body.String() != got.Body.String() || read.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("receipt read", read.Code)
	}
	if after, err := ledger.Snapshot(ctx, scope); err != nil || after != cut {
		t.Fatal("review changed writer authority", err)
	}
	var tables int
	if err := f.server.Store.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_schema WHERE name LIKE 'regional_review_%'`).Scan(&tables); err != nil || tables != 0 {
		t.Fatal("review state duplicated into control SQLite", err)
	}
	var confirmations int
	if err := reopened.Store.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit WHERE action='regional_review_checkpoint_confirmed'`).Scan(&confirmations); err != nil || confirmations != 2 {
		t.Fatal("durable confirmations should include genesis and one receipt", confirmations, err)
	}
	if anchor, err := reopened.Store.RegionalReviewAnchor(ctx); err != nil || anchor == nil || anchor.Sequence != 1 || anchor.Head != receipt.Head {
		t.Fatal("HTTP acknowledgement was not pinned in local audit", err)
	}
	if valid, err := reopened.Store.VerifyAudit(ctx); err != nil || !valid {
		t.Fatal("local acknowledgement audit", err)
	}
	// The older history is internally sound but cannot satisfy the local
	// independently signed confirmation, even before a new mutation.
	func() {
		older, err := regional.OpenReviewAuthority(ctx, earlier, []byte(f.config.AuditKey), false)
		if err != nil {
			t.Fatal("older authority not internally valid", err)
		}
		primary := reopened.regionalReview
		reopened.regionalReview = older
		defer func() { reopened.regionalReview = primary; _ = older.Close() }()
		if changed := f.request(t, "PUT", path, approver, input); changed.Code != 503 {
			t.Fatal("old authority accepted new mutation", changed.Code)
		}
		if read := f.request(t, "GET", path, approver, nil); read.Code != 503 {
			t.Fatal("old authority accepted read", read.Code)
		}
		if checkpoint, err := older.Checkpoint(ctx); err != nil || checkpoint != initial {
			t.Fatal("old authority was modified", err)
		}
	}()
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", earlierConfigPath, wrongConfigPath} {
		mismatched := f.config
		mismatched.RegionalReviewConfig = path
		if server, err := New(ctx, mismatched); !errors.Is(err, regional.ErrReviewAuthority) || server != nil {
			if server != nil {
				server.Close()
			}
			t.Fatal("confirmed authority configuration reopened incorrectly", err)
		}
	}
	restarted, err := New(ctx, f.config)
	if err != nil {
		t.Fatal("normal restart", err)
	}
	f.server = restarted
	defer restarted.Close()
	approver = loginTestOperator(t, f, approverKey)
	if read := f.request(t, "GET", path, approver, nil); read.Code != 200 || read.Body.String() != got.Body.String() {
		t.Fatal("receipt missing after restart", read.Code)
	}
	if _, err := restarted.operatorRegistry().Apply(ctx, operator.Mutation{ID: "test-approver", Action: "suspend", Revision: 1}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if read := f.request(t, "GET", path, approver, nil); read.Code != 401 && read.Code != 403 {
		t.Fatal("revoked account read receipt", read.Code)
	}
	if checkpoint, err := regional.VerifyReviewAuthority(ctx, config, []byte(f.config.AuditKey), receipt.Head); err != nil || checkpoint.Sequence != 1 {
		t.Fatal("actual regional write count", err)
	}
	if _, err := regional.VerifyReviewAuthority(ctx, config, []byte(f.config.AuditKey), initial.Head); !errors.Is(err, regional.ErrReviewAuthority) {
		t.Fatal("independent baseline mismatch", err)
	}
}
