package defensereview

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

const queueCapacity = 128
const leaseDuration = 30 * time.Second

const queueSchema = `
CREATE TABLE review_identity (
 singleton INTEGER PRIMARY KEY CHECK(singleton=1),
 site TEXT NOT NULL, case_key TEXT NOT NULL, audit_key TEXT NOT NULL
);
CREATE TABLE review_tasks (
 id TEXT PRIMARY KEY, case_digest TEXT NOT NULL, event TEXT NOT NULL,
 case_bundle BLOB NOT NULL, submitted INTEGER NOT NULL,
 stage INTEGER NOT NULL DEFAULT 0 CHECK(stage BETWEEN 0 AND 6),
 proposal BLOB NOT NULL, audit BLOB, failure TEXT NOT NULL DEFAULT '',
 lease TEXT NOT NULL DEFAULT '', deadline INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX review_tasks_stage ON review_tasks(stage, submitted, id);
`

type Queue struct {
	db                      *sql.DB
	site                    string
	casePublic, auditPublic ed25519.PublicKey
	now                     func() time.Time
}

type QueueStatus struct {
	ID       string   `json:"id"`
	Case     string   `json:"case_snapshot_sha256"`
	Event    string   `json:"event_id"`
	Next     string   `json:"next_role,omitempty"`
	State    string   `json:"state"`
	Proposal Proposal `json:"proposal"`
	Audit    *Audit   `json:"audit,omitempty"`
}

type claimedReview struct {
	id, digest, event, token string
	raw, plan                []byte
	stage                    int
}

var ErrQueueCapacity = errors.New("review queue is at capacity")

var ErrExpiredReviewLease = errors.New("review lease expired or changed")

// OpenQueue binds a dedicated database to one site and a pair of independently
// trusted keys. The database must live in a private operator-managed directory.
func OpenQueue(ctx context.Context, path, site string, caseKey, auditKey ed25519.PublicKey, initialize bool) (*Queue, error) {
	if site == "" || len(caseKey) != ed25519.PublicKeySize || len(auditKey) != ed25519.PublicKeySize || bytes.Equal(caseKey, auditKey) {
		return nil, errors.New("queue requires a site and separate case and auditor public keys")
	}
	options := url.Values{"_pragma": {"busy_timeout(5000)", "synchronous(FULL)"}, "_txlock": {"immediate"}, "mode": {"rw"}}
	if initialize {
		options.Add("_pragma", "journal_mode(WAL)")
	}
	uri, err := sqliteutil.DSN(path, options)
	if err != nil {
		return nil, err
	}
	if initialize {
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return nil, err
		}
		if err := file.Close(); err != nil {
			return nil, err
		}
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("queue database must be a private regular file")
	}
	if runtime.GOOS != "windows" {
		switch info.Mode().Perm() {
		case 0600:
		case 0660:
			parent, err := os.Lstat(filepath.Dir(path))
			if err != nil || !parent.IsDir() || parent.Mode().Perm()&0007 != 0 {
				return nil, errors.New("group-shared queue requires a private directory")
			}
		default:
			return nil, errors.New("queue database permissions must be 0600 or 0660")
		}
	}
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	q := &Queue{db: db, site: site, casePublic: bytes.Clone(caseKey), auditPublic: bytes.Clone(auditKey), now: time.Now}
	caseID, auditID := hexSHA(caseKey), hexSHA(auditKey)
	if initialize {
		err = q.initialize(ctx, caseID, auditID)
	} else {
		var storedSite, storedCase, storedAudit string
		err = db.QueryRowContext(ctx, "SELECT site,case_key,audit_key FROM review_identity WHERE singleton=1").Scan(&storedSite, &storedCase, &storedAudit)
		if err == nil && (site != storedSite || caseID != storedCase || auditID != storedAudit) {
			err = errors.New("queue site or trusted key does not match")
		}
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return q, nil
}

func (q *Queue) initialize(ctx context.Context, caseID, auditID string) error {
	tx, err := q.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, queueSchema); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO review_identity VALUES (1,?,?,?)", q.site, caseID, auditID); err != nil {
		return err
	}
	return tx.Commit()
}

func (q *Queue) Close() error { return q.db.Close() }

func (q *Queue) Enqueue(ctx context.Context, raw []byte, event string) (QueueStatus, error) {
	bundle, err := casework.Verify(bytes.NewReader(raw), q.casePublic)
	if err != nil {
		return QueueStatus{}, err
	}
	_, p, err := startInvestigation(bundle, event)
	if err != nil {
		return QueueStatus{}, err
	}
	if p.Site != q.site {
		return QueueStatus{}, errors.New("case is outside the queue site")
	}
	id := queueID(p.Case, p.Event)
	encoded, err := json.Marshal(p)
	if err != nil {
		return QueueStatus{}, err
	}
	_, err = q.db.ExecContext(ctx, `INSERT INTO review_tasks
	 (id,case_digest,event,case_bundle,submitted,proposal)
	 SELECT ?,?,?,?,?,? WHERE (SELECT count(*) FROM review_tasks) < ?
	 ON CONFLICT(id) DO NOTHING`, id, p.Case, p.Event, raw, q.now().UnixMilli(), encoded, queueCapacity)
	if err != nil {
		return QueueStatus{}, err
	}
	status, err := q.Status(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrQueueCapacity
	}
	return status, err
}

func queueID(digest, event string) string {
	return hexSHA([]byte("sahara:review-job:v1\x00" + digest + ":" + event))
}

func (q *Queue) Status(ctx context.Context, id string) (QueueStatus, error) {
	var status QueueStatus
	var stage int
	var proposal, audit []byte
	var failure string
	if err := q.db.QueryRowContext(ctx, `SELECT id,case_digest,event,stage,proposal,audit,failure
	  FROM review_tasks WHERE id=?`, id).Scan(&status.ID, &status.Case, &status.Event, &stage, &proposal, &audit, &failure); err != nil {
		return status, err
	}
	if err := json.Unmarshal(proposal, &status.Proposal); err != nil {
		return status, err
	}
	switch {
	case failure != "":
		status.State = failure
	case stage < len(roles):
		status.State, status.Next = "pending", roles[stage]
	default:
		if err := json.Unmarshal(audit, &status.Audit); err != nil || status.Audit == nil {
			return status, errors.New("completed review lacks its audit")
		}
		var raw []byte
		if err := q.db.QueryRowContext(ctx, "SELECT case_bundle FROM review_tasks WHERE id=?", id).Scan(&raw); err != nil {
			return status, err
		}
		bundle, err := casework.Verify(bytes.NewReader(raw), q.casePublic)
		if err != nil {
			return status, err
		}
		if bundle.Digest != status.Case || status.Proposal.Site != q.site ||
			status.Proposal.Event != status.Event || queueID(status.Case, status.Event) != id {
			return status, errors.New("completed audit differs from its registered case")
		}
		if err := verifyAudit(bundle, status.Proposal, *status.Audit, q.auditPublic); err != nil {
			return status, err
		}
		status.State = status.Audit.Result
	}
	return status, nil
}

// WorkOnce claims only tasks at the specified role. The auditor is the sole
// worker that can submit a signed terminal verdict.
func (q *Queue) WorkOnce(ctx context.Context, role string, signer ed25519.PrivateKey) (bool, error) {
	stage := slices.Index(roles[:], role)
	if stage < 0 {
		return false, errors.New("unknown review role")
	}
	if role == "auditor" {
		if len(signer) != ed25519.PrivateKeySize || !bytes.Equal(signer.Public().(ed25519.PublicKey), q.auditPublic) {
			return false, errors.New("auditor seed does not match the configured independent key")
		}
	} else if len(signer) != 0 {
		return false, errors.New("only the auditor worker accepts a private key")
	}
	item, err := q.claim(ctx, stage)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	proposal, bundle, err := q.evaluate(item)
	if err != nil {
		return true, q.complete(ctx, item, nil, nil, "evidence_rejected")
	}
	encoded, err := json.Marshal(proposal)
	if err != nil {
		return true, err
	}
	var audit []byte
	if role == "auditor" {
		record, err := MakeAudit(bundle, proposal, signer, false)
		if err != nil {
			return true, q.complete(ctx, item, nil, nil, "evidence_rejected")
		}
		audit, err = json.Marshal(record)
		if err != nil {
			return true, err
		}
	}
	return true, q.complete(ctx, item, encoded, audit, "")
}

func (q *Queue) claim(ctx context.Context, stage int) (claimedReview, error) {
	var item claimedReview
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return item, err
	}
	item.token = hex.EncodeToString(nonce[:])
	tx, err := q.db.BeginTx(ctx, nil)
	if err != nil {
		return item, err
	}
	defer tx.Rollback()
	now := q.now()
	err = tx.QueryRowContext(ctx, `UPDATE review_tasks SET lease=?, deadline=?
	 WHERE id=(SELECT id FROM review_tasks WHERE stage=? AND failure='' AND deadline<=? ORDER BY submitted,id LIMIT 1)
	 RETURNING id,case_digest,event,case_bundle,proposal,stage`,
		item.token, now.Add(leaseDuration).UnixMilli(), stage, now.UnixMilli()).
		Scan(&item.id, &item.digest, &item.event, &item.raw, &item.plan, &item.stage)
	if err != nil {
		return item, err
	}
	return item, tx.Commit()
}

func (q *Queue) evaluate(item claimedReview) (Proposal, casework.Bundle, error) {
	bundle, err := casework.Verify(bytes.NewReader(item.raw), q.casePublic)
	if err != nil {
		return Proposal{}, bundle, err
	}
	i, p, err := startInvestigation(bundle, item.event)
	if err != nil {
		return Proposal{}, bundle, err
	}
	if p.Site != q.site || p.Case != item.digest || queueID(p.Case, p.Event) != item.id {
		return Proposal{}, bundle, errors.New("case differs from its registered queue scope")
	}
	for len(p.Steps) < item.stage {
		if err := i.advance(&p); err != nil {
			return Proposal{}, bundle, err
		}
	}
	prior := p
	var version struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(item.plan, &version); err != nil {
		return Proposal{}, bundle, err
	}
	if version.Version == 1 {
		prior, err = legacyProposal(bundle, item.event, item.stage)
		if err != nil {
			return Proposal{}, bundle, err
		}
	}
	expected, err := json.Marshal(prior)
	if err != nil || !bytes.Equal(expected, item.plan) {
		return Proposal{}, bundle, errors.New("stored role handoff disagrees with retained evidence")
	}
	if item.stage < len(roles)-1 {
		err = i.advance(&p)
	}
	return p, bundle, err
}

func (q *Queue) complete(ctx context.Context, item claimedReview, proposal, audit []byte, failure string) error {
	increment := 1
	if failure != "" {
		proposal = item.plan
		increment = 0
	}
	tx, err := q.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE review_tasks
	 SET stage=stage+?,proposal=?,audit=?,failure=?,lease='',deadline=0
	 WHERE id=? AND stage=? AND lease=? AND deadline>?`,
		increment, proposal, audit, failure, item.id, item.stage, item.token, q.now().UnixMilli())
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		err = ErrExpiredReviewLease
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}
