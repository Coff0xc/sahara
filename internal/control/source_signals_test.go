package control

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privacy"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sourcecontext"
	"github.com/Coff0xc/sahara/internal/store"
)

func TestSourceSignalsApprovedLocalEvidence(t *testing.T) {
	const site = "tenant/east/site/east"
	const peer = "13.14.15.16" // isolated in-memory fixture
	f := newControlFixtureWithConfig(t, func(cfg *config.Config) { cfg.EnterpriseSite = site; cfg.RequireEvidenceApproval = true })
	session, event := pushContextFixture(t, f, peer)
	ref := privacy.Digest(f.config.PrivacyKey, "source-v1:"+peer, 32)
	now := time.Now().UTC().Truncate(time.Second)
	from, until := now.Add(-time.Hour), now.Add(time.Hour)
	raw, err := json.Marshal(map[string]any{
		"format": sourcecontext.BundleFormat, "published_at": from, "expires_at": until, "entries": []any{}, "tor_bulk": peer + "\n",
		"vpn": []any{map[string]any{
			"site": site, "gateway_ref": strings.Repeat("3", 32), "receipt_ref": strings.Repeat("4", 32), "session_id": session, "event_id": event,
			"source_ref": ref, "valid_from": from, "valid_until": until,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "references")
	file := filepath.Join(dir, "local.indicators.json")
	if privatefile.Mkdir(dir) != nil || privatefile.WriteExclusive(file, raw) != nil {
		t.Fatal("private fixture")
	}
	hash := sha256.Sum256(raw)
	pin := hex.EncodeToString(hash[:])
	f.server.sourceContext = sourcecontext.OpenWithIndicators(f.config.StateDir, "", "", file, pin)
	path := "/api/v1/sessions/" + session + "/source-identity?context=signals"
	reader := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Evidence))
	reviewer := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Approver))
	for _, token := range []string{reader, f.admin} {
		if res := f.request(t, "POST", path, token, nil); res.Code != 403 {
			t.Fatal("unapproved access", res.Code)
		}
	}
	var grant store.EvidenceRequest
	req := f.request(t, "POST", "/api/v1/evidence-requests", reader, store.AccessInput{Resource: "source", Object: session, Reason: "triage"})
	if req.Code != 200 || json.Unmarshal(req.Body.Bytes(), &grant) != nil || grant.State != "pending" {
		t.Fatal("request grant", req.Code)
	}
	approval := "/api/v1/approvals/evidence/" + grant.ID
	if res := f.request(t, "POST", approval+"/approve", reviewer, map[string]int{"expected_version": 1}); res.Code != 200 {
		t.Fatal("approve", res.Code)
	}
	if res := f.request(t, "POST", path, reader, map[string]string{"ip": peer}); res.Code != 422 {
		t.Fatal("client lookup", res.Code)
	}
	res := f.request(t, "POST", path, reader, nil)
	var out sourcecontext.Report
	if res.Code != 200 || res.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(res.Body.Bytes(), &out) != nil || len(out.Claims) != 2 {
		t.Fatal("offline checks", res.Code, len(out.Claims))
	}
	for _, secret := range []string{peer, site, ref, pin, session, event, file, strings.Repeat("3", 32), strings.Repeat("4", 32)} {
		if strings.Contains(res.Body.String(), secret) {
			t.Fatal("sensitive information in report")
		}
	}
	var detail string
	if err := f.server.Store.DB.QueryRow("SELECT detail FROM audit WHERE action='source_identity_accessed' ORDER BY id DESC LIMIT 1").Scan(&detail); err != nil || !strings.Contains(detail, grant.ID) {
		t.Fatal("unbound read", err)
	}
	if _, err := f.server.Store.DB.Exec("UPDATE event_evidence SET source_ref=? WHERE event_id=?", strings.Repeat("5", 32), event); err != nil {
		t.Fatal(err)
	}
	if res := f.request(t, "POST", path, reader, nil); res.Code != 503 || strings.Contains(res.Body.String(), peer) {
		t.Fatal("evidence mismatch", res.Code)
	}
	if res := f.request(t, "POST", approval+"/revoke", reviewer, map[string]int{"expected_version": 2}); res.Code != 200 {
		t.Fatal("revoke", res.Code)
	}
	if res := f.request(t, "POST", path, reader, nil); res.Code != 403 {
		t.Fatal("revoked access", res.Code)
	}
}

func TestSourceSignalsVoluntaryPair(t *testing.T) {
	f := newControlFixture(t)
	session, event := pushContextFixture(t, f, "198.51.100.47")
	const sample = `{"body":"private_fixture","simflow":{"entry":"http","kind":"business","group":"manufacturing","action":"inspect","code":"ok","status":200,"replayed":false,"self_language":"match","self_time":"unknown"}}`
	for i, change := range [][2]string{{"match", "match"}, {"match", "private_fixture"}, {"false", "true"}, {"http", "mcp"}, {"inspect", "history"}, {"200", "409"}, {"self_time", "other"}, {"inspect", "transition"}} {
		raw := strings.Replace(sample, change[0], change[1], 1)
		if _, err := f.server.Store.DB.Exec("UPDATE events SET method='POST',target='simflow',response=? WHERE id=?", raw, event); err != nil {
			t.Fatal(err)
		}
		var out sourcecontext.Report
		if err := f.server.Store.Read(t.Context(), func(tx *sql.Tx) error {
			var err error
			out, err = sessionSignalsTx(t.Context(), tx, session)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(out)
		if strings.Contains(string(data), "private_fixture") || (len(out.Claims) == 2) != (i == 0) || i != 0 && len(out.Claims) != 0 {
			t.Fatal("invalid self projection", i)
		}
	}
	var reads int
	if err := f.server.Store.DB.QueryRow("SELECT COUNT(*) FROM audit WHERE action='source_identity_accessed'").Scan(&reads); err != nil || reads != 0 {
		t.Fatal("path read touched sealed data")
	}
}
