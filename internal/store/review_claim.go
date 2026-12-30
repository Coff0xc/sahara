package store

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/config"
)

// Keep the original table and owner domain for paired restore compatibility.
// One persisted owner per rule slot. A generation survives release
// and rule replacement; neither lease expiration nor restart resets fencing.
const reviewClaimSchema = `CREATE TABLE IF NOT EXISTS review_readonly_claims (
 slot INTEGER PRIMARY KEY CHECK(slot BETWEEN 1 AND 8), generation INTEGER NOT NULL CHECK(generation>0),
 version INTEGER NOT NULL CHECK(version>0), cursor INTEGER NOT NULL CHECK(cursor>=0),
 scope_sha256 TEXT NOT NULL, owner_ref TEXT NOT NULL, expires_ms INTEGER NOT NULL, active INTEGER NOT NULL CHECK(active IN (0,1)));`

const (
	reviewClaimLifetime   = 5 * time.Second
	AssistedReviewWorkers = 2
)

var ErrReviewClaimStale = errors.New("review claim expired or superseded")

type ReviewClaimRequest struct {
	ModelTimeout  time.Duration
	Slot, Version int
	Assist        bool
	Cursor        int64
	Scope         ReviewScope
	Owner         string
}

type ReadOnlyReviewClaim = ReviewClaim

type ReviewClaim struct {
	Slot, Version int
	Assist        bool
	Cursor        int64
	ScopeSHA256   string
	Generation    int64
	ExpiresMS     int64
	Owner         string `json:"-"`
}

type reviewClaimRow struct {
	Generation  int64
	Version     int
	Cursor      int64
	ScopeSHA256 string
	OwnerRef    string
	ExpiresMS   int64
	Active      bool
}

func reviewClaimScope(scope ReviewScope) (string, error) {
	raw, err := canonical.Marshal(scope)
	if err != nil {
		return "", err
	}
	return reviewRunDigest(raw), nil
}

func (s *Store) reviewClaimOwner(owner string) string {
	mac := hmac.New(sha256.New, s.AuditKey)
	mac.Write([]byte("sahara/read-only-review-claim-owner/v1/" + owner))
	return hex.EncodeToString(mac.Sum(nil))
}

func readClaimRule(ctx context.Context, tx *sql.Tx, request ReviewClaimRequest) error {
	var version int
	var cursor int64
	var options []byte
	if err := tx.QueryRowContext(ctx, `SELECT version,cursor,options FROM review_rules WHERE id=?`, request.Slot).Scan(&version, &cursor, &options); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrReviewVersion
		}
		return err
	}
	var rule reviewRuleIdentity
	if json.Unmarshal(options, &rule) != nil || version != request.Version || cursor != request.Cursor || !rule.Enabled || rule.Assist != request.Assist || rule.Scope != request.Scope {
		return ErrReviewVersion
	}
	current, err := reviewScopeCurrent(ctx, tx, rule.Scope)
	if err != nil {
		return err
	}
	if !current {
		return ErrReviewVersion
	}
	return nil
}

func readReviewClaim(ctx context.Context, tx *sql.Tx, slot int) (reviewClaimRow, bool, error) {
	var row reviewClaimRow
	err := tx.QueryRowContext(ctx, `SELECT generation,version,cursor,scope_sha256,owner_ref,expires_ms,active FROM review_readonly_claims WHERE slot=?`, slot).Scan(&row.Generation, &row.Version, &row.Cursor, &row.ScopeSHA256, &row.OwnerRef, &row.ExpiresMS, &row.Active)
	if errors.Is(err, sql.ErrNoRows) {
		return row, false, nil
	}
	return row, err == nil, err
}

// ClaimReadOnlyReview grants a bounded, idempotent claim only for a current
// enabled no-model rule with a real unprocessed stream watermark. A competing
// claimant receives false without moving the authoritative generation.
func (s *Store) ClaimReadOnlyReview(ctx context.Context, request ReviewClaimRequest) (ReadOnlyReviewClaim, bool, error) {
	if request.Assist {
		return ReviewClaim{}, false, ErrReviewVersion
	}
	return s.ClaimReview(ctx, request)
}

func (s *Store) ClaimReview(ctx context.Context, request ReviewClaimRequest) (ReviewClaim, bool, error) {
	var claim ReviewClaim
	if request.Slot < 1 || request.Slot > 8 || request.Version < 1 || request.Cursor < 0 || !validModelCallID(request.Owner) {
		return claim, false, ErrReviewVersion
	}
	scope, err := reviewClaimScope(request.Scope)
	if err != nil {
		return claim, false, err
	}
	owner := s.reviewClaimOwner(request.Owner)
	var acquired bool
	err = s.Write(ctx, func(tx *sql.Tx) error {
		if err := readClaimRule(ctx, tx, request); err != nil {
			return err
		}
		var head int64
		if err := tx.QueryRowContext(ctx, `SELECT coalesce((SELECT seq FROM sqlite_sequence WHERE name='siem_offsets'),0)`).Scan(&head); err != nil {
			return err
		}
		if head < request.Cursor {
			return ErrReviewVersion
		}
		if head == request.Cursor {
			return nil
		}
		if err := s.managementSchema(ctx, tx, reviewClaimSchema, "review_readonly_claims"); err != nil {
			return err
		}
		previous, found, err := readReviewClaim(ctx, tx, request.Slot)
		if err != nil {
			return err
		}
		now := time.Now().UTC().UnixMilli()
		same := previous.Version == request.Version && previous.Cursor == request.Cursor && previous.ScopeSHA256 == scope
		if found && previous.Active && same && now < previous.ExpiresMS {
			if previous.OwnerRef == owner {
				claim = ReviewClaim{Slot: request.Slot, Version: request.Version, Assist: request.Assist, Cursor: request.Cursor, ScopeSHA256: scope, Generation: previous.Generation, ExpiresMS: previous.ExpiresMS, Owner: request.Owner}
				acquired = true
			}
			return nil
		}
		if previous.Generation == math.MaxInt64 || found && (previous.Version > request.Version || previous.Version == request.Version && previous.Cursor > request.Cursor) {
			return ErrReviewClaimStale
		}
		cause := "initial"
		if found {
			switch {
			case !previous.Active:
				cause = "released"
			case previous.Version != request.Version:
				cause = "rule_changed"
			case previous.Cursor != request.Cursor:
				cause = "cursor_advanced"
			case now >= previous.ExpiresMS:
				cause = "expired"
			default:
				return ErrReviewClaimStale
			}
		}
		lifetime := reviewClaimLifetime
		if request.Assist {
			// The same writer lock covers capacity and slot ownership across processes.
			var running int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM review_readonly_claims c
 JOIN review_rules r ON r.id=c.slot AND r.version=c.version AND r.cursor=c.cursor
 WHERE c.active=1 AND c.expires_ms>? AND json_extract(CAST(r.options AS TEXT),'$.assist')=1`, now).Scan(&running); err != nil {
				return err
			}
			if running >= AssistedReviewWorkers {
				return nil
			}
			// Fit one slow call, its settlement and the local batch commit.
			// Fast calls may share the lease. Do not tie up a dead owner's
			// slot for four full provider deadlines.
			lifetime = max(25*time.Second, min(request.ModelTimeout, config.MaxReviewTimeout)+15*time.Second)
		}
		claim = ReviewClaim{Slot: request.Slot, Version: request.Version, Assist: request.Assist, Cursor: request.Cursor, ScopeSHA256: scope, Generation: previous.Generation + 1, ExpiresMS: now + lifetime.Milliseconds(), Owner: request.Owner}
		res, err := tx.ExecContext(ctx, `INSERT INTO review_readonly_claims(slot,generation,version,cursor,scope_sha256,owner_ref,expires_ms,active) VALUES(?,?,?,?,?,?,?,1)
 ON CONFLICT(slot) DO UPDATE SET generation=excluded.generation,version=excluded.version,cursor=excluded.cursor,scope_sha256=excluded.scope_sha256,owner_ref=excluded.owner_ref,expires_ms=excluded.expires_ms,active=1
 WHERE review_readonly_claims.generation=?`, claim.Slot, claim.Generation, claim.Version, claim.Cursor, scope, owner, claim.ExpiresMS, previous.Generation)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			if err != nil {
				return err
			}
			return ErrReviewClaimStale
		}
		if err := s.Audit(ctx, tx, "review_claim_acquired", map[string]any{"slot": claim.Slot, "version": claim.Version, "cursor": claim.Cursor, "generation": claim.Generation, "previous_generation": previous.Generation, "scope_sha256": scope, "owner_ref": owner, "expires_ms": claim.ExpiresMS, "cause": cause}); err != nil {
			return err
		}
		acquired = true
		return nil
	})
	if err != nil {
		return ReviewClaim{}, false, err
	}
	return claim, acquired, nil
}

// Called by the result writer before the existing cursor CAS, inside the
// same transaction. These helpers are deliberately unexported so a claim
// cannot be released separately from the committed material.
func (s *Store) checkReviewClaimTx(ctx context.Context, tx *sql.Tx, claim ReviewClaim, batch ReviewBatch) error {
	if claim.Slot != batch.Slot || claim.Version != batch.Version || claim.Cursor != batch.Cursor || claim.Generation < 1 || !validModelCallID(claim.Owner) {
		return ErrReviewClaimStale
	}
	scope, err := reviewClaimScope(batch.Scope)
	if err != nil {
		return err
	}
	if scope != claim.ScopeSHA256 {
		return ErrReviewClaimStale
	}
	if err := readClaimRule(ctx, tx, ReviewClaimRequest{Slot: claim.Slot, Version: claim.Version, Assist: claim.Assist, Cursor: claim.Cursor, Scope: batch.Scope, Owner: claim.Owner}); err != nil {
		return err
	}
	row, found, err := readReviewClaim(ctx, tx, claim.Slot)
	if err != nil {
		return err
	}
	if !found || !row.Active || row.Generation != claim.Generation || row.Version != claim.Version || row.Cursor != claim.Cursor || row.ScopeSHA256 != scope || row.OwnerRef != s.reviewClaimOwner(claim.Owner) || row.ExpiresMS != claim.ExpiresMS || time.Now().UTC().UnixMilli() >= row.ExpiresMS {
		return ErrReviewClaimStale
	}
	return nil
}

func (s *Store) checkReadOnlyReviewClaimTx(ctx context.Context, tx *sql.Tx, claim ReadOnlyReviewClaim, batch ReviewBatch) error {
	if claim.Assist {
		return ErrReviewClaimStale
	}
	if err := s.checkReviewClaimTx(ctx, tx, claim, batch); err != nil {
		return err
	}
	for _, run := range batch.Completed {
		var material reviewRunModelMaterial
		if json.Unmarshal(run.Raw, &material) != nil || material.Result.Source != "deterministic" || material.Result.Reserved || material.Result.CallID != "" {
			return ErrReviewClaimStale
		}
	}
	return nil
}

func (s *Store) requireReviewClaimTx(ctx context.Context, tx *sql.Tx, batch ReviewBatch) error {
	if batch.Claim != nil {
		if batch.Claim.Assist {
			if err := s.checkReviewClaimTx(ctx, tx, *batch.Claim, batch); err != nil {
				return err
			}
			return checkReviewReservations(ctx, tx, batch)
		}
		return s.checkReadOnlyReviewClaimTx(ctx, tx, *batch.Claim, batch)
	}
	var options []byte
	if err := tx.QueryRowContext(ctx, `SELECT options FROM review_rules WHERE id=? AND version=? AND cursor=?`, batch.Slot, batch.Version, batch.Cursor).Scan(&options); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrReviewVersion
		}
		return err
	}
	var rule reviewRuleIdentity
	if json.Unmarshal(options, &rule) != nil {
		return ErrReviewVersion
	}
	if rule.Enabled || len(batch.Completed) != 0 || len(batch.Skipped) != 0 {
		return ErrReviewClaimStale
	}
	return nil
}

func (s *Store) releaseReadOnlyReviewClaimTx(ctx context.Context, tx *sql.Tx, claim ReadOnlyReviewClaim, through int64) error {
	return s.releaseReviewClaimTx(ctx, tx, claim, through, false)
}

func (s *Store) releaseReviewClaimTx(ctx context.Context, tx *sql.Tx, claim ReviewClaim, through int64, pending bool) error {
	if through < claim.Cursor || through == claim.Cursor && !pending {
		return ErrReviewClaimStale
	}
	var version int
	var cursor int64
	if err := tx.QueryRowContext(ctx, `SELECT version,cursor FROM review_rules WHERE id=?`, claim.Slot).Scan(&version, &cursor); err != nil {
		return err
	}
	if version != claim.Version || cursor != through {
		return ErrReviewClaimStale
	}
	owner := s.reviewClaimOwner(claim.Owner)
	res, err := tx.ExecContext(ctx, `UPDATE review_readonly_claims SET active=0,cursor=? WHERE slot=? AND generation=? AND version=? AND cursor=? AND scope_sha256=? AND owner_ref=? AND active=1 AND expires_ms=? AND expires_ms>?`, through, claim.Slot, claim.Generation, claim.Version, claim.Cursor, claim.ScopeSHA256, owner, claim.ExpiresMS, time.Now().UTC().UnixMilli())
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		if err != nil {
			return err
		}
		return ErrReviewClaimStale
	}
	result := "committed"
	if pending {
		result = "pending"
	}
	return s.Audit(ctx, tx, "review_claim_released", map[string]any{"slot": claim.Slot, "version": claim.Version, "from_cursor": claim.Cursor, "through_cursor": through, "generation": claim.Generation, "owner_ref": owner, "result": result})
}
