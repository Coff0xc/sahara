package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/agentgateway"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/insider"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/google/uuid"
)

func TestAgentDeadletterLocalLifecycle(t *testing.T) {
	ctx := t.Context()
	root, err := privatefile.MkdirTemp(t.TempDir(), "review")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := privatefile.MkdirTemp(root, "agent")
	if err != nil {
		t.Fatal(err)
	}
	action := insider.Action{EventID: uuid.NewString(), AgentID: "synthetic-id", Principal: "synthetic-owner", Action: "read", Resource: "/workspace/synthetic-object", Purpose: "synthetic-private", ObservedAt: model.Epoch(time.Now())}
	token, approve := strings.Repeat("s", 40), strings.Repeat("v", 40)
	var deliveries, checks atomic.Int32
	var approved atomic.Bool
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("bad test auth")
			w.WriteHeader(403)
			return
		}
		switch r.URL.Path {
		case "/internal/v1/heartbeat":
			io.WriteString(w, `{"status":"ok","agent_dead_version":1}`)
		case "/internal/v1/agent-actions":
			var incoming insider.Action
			if json.NewDecoder(r.Body).Decode(&incoming) != nil || incoming != action {
				t.Error("changed data or corrupt record forwarded")
			}
			if deliveries.Add(1) == 1 {
				w.WriteHeader(422)
				return
			}
			w.WriteHeader(202)
			json.NewEncoder(w).Encode(map[string]any{"event_id": action.EventID})
		case "/internal/v1/agent-actions/preflight":
			checks.Add(1)
			var body map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 3 || body["event_id"] != action.EventID || body["sensor_id"] != "local-agent" || body["observed_at"] != action.ObservedAt {
				t.Error("unexpected preflight contents")
			}
			if !approved.Load() {
				w.WriteHeader(409)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"status": "eligible", "event_id": action.EventID})
		default:
			t.Error("unexpected path")
			w.WriteHeader(404)
		}
	}))
	defer hub.Close()
	evidence, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	profile := fmt.Sprintf("TRAP_NODE_ID=local\nTRAP_SENSOR_ID=local-agent\nTRAP_SENSOR_TOKEN=%s\nTRAP_PRIVACY_KEY=%s\nTRAP_APPROVER_TOKEN=%s\nTRAP_EVIDENCE_KEY=%s\nTRAP_PERSONA_SEED=%s\nTRAP_CONTROL_URL=%s\nTRAP_CONTROL_ALLOW_HTTP=true\nTRAP_SPOOL_LIMIT=10\n", token, strings.Repeat("p", 40), approve, evidence, strings.Repeat("a", 64), hub.URL)
	if err = privatefile.WriteExclusive(filepath.Join(dir, ".env"), []byte(profile)); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	reused := cfg
	reused.ApproverToken = strings.TrimSuffix(evidence, "=")
	reusedFile := filepath.Join(root, "reuse.token")
	if err = privatefile.WriteExclusive(reusedFile, []byte(reused.ApproverToken+"\n")); err != nil {
		t.Fatal(err)
	}
	if (agentReviewOptions{state: dir, approval: reusedFile}).approved(reused) {
		t.Fatal("approval reused the evidence key")
	}
	badID := uuid.NewString()
	run := func(ok bool, args ...string) []byte {
		t.Helper()
		var out, stderr bytes.Buffer
		err := Run(ctx, append([]string{"agent-deadletter"}, args...), &out, &stderr)
		public := out.String() + stderr.String() + fmt.Sprint(err)
		for _, secret := range []string{action.EventID, badID, action.AgentID, action.Principal, action.Resource, action.Purpose, token, approve, evidence, dir, "private-damaged"} {
			if strings.Contains(public, secret) {
				t.Fatal("sensitive CLI output")
			}
		}
		if ok != (err == nil) || !ok && out.Len() > 0 {
			t.Fatal("unexpected CLI result", args[0], err)
		}
		return out.Bytes()
	}
	run(false, "list", "--state-dir", dir)
	if _, err = os.Stat(filepath.Join(dir, "agent-outbox.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("maintenance created a missing queue")
	}
	gateway, err := agentgateway.New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer gateway.Close()
	damaged := []byte("private-damaged\x00\xff{")
	if _, err = gateway.Outbox.DB.Exec("INSERT INTO agent_outbox VALUES(?,?,?)", badID, string(damaged), model.Epoch(time.Now().Add(-time.Minute))); err != nil {
		t.Fatal(err)
	}
	if err = gateway.Outbox.Put(ctx, action); err != nil {
		t.Fatal(err)
	}
	if err = gateway.Synchronize(ctx); err != nil {
		t.Fatal(err)
	}
	aliased := filepath.Join(root, "aliased.db")
	if err := os.Link(filepath.Join(dir, "agent-outbox.db"), aliased); err == nil {
		run(false, "list", "--state-dir", dir)
		if err := os.Remove(aliased); err != nil {
			t.Fatal(err)
		}
	}
	run(false, "list", "--state-dir", dir, "--limit", "51")
	run(false, "list", "--state-dir", dir, "--after", "private-damaged")
	run(false, "list", "--state-dir", dir, "--private-damaged")
	var page, next delivery.DeadPage
	if json.Unmarshal(run(true, "list", "--state-dir", dir, "--limit", "1"), &page) != nil || page.Next == "" || len(page.Items) != 1 || page.Summary.Invalid != 1 || page.Summary.Control422 != 1 {
		t.Fatal("first page")
	}
	if json.Unmarshal(run(true, "list", "--state-dir", dir, "--after", page.Next), &next) != nil || next.Next != "" || len(next.Items) != 1 {
		t.Fatal("last page")
	}
	key := filepath.Join(root, "external.key")
	if err = Run(ctx, []string{"site-snapshot", "keygen", "--key", key}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	reusedKey := filepath.Join(root, "reuse.key")
	if err = privatefile.WriteExclusive(reusedKey, []byte(strings.TrimSuffix(evidence, "=")+"\n")); err != nil {
		t.Fatal(err)
	}
	reusedArchive := filepath.Join(root, "reuse.agent.age")
	run(false, "archive", "--state-dir", dir, "--item", page.Items[0].Ref, "--archive", reusedArchive, "--key", reusedKey)
	if _, err := os.Stat(reusedArchive); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("archive was created using the evidence key")
	}
	approval, other := filepath.Join(root, "approval.token"), filepath.Join(root, "other.token")
	if privatefile.WriteExclusive(approval, []byte(approve+"\n")) != nil || privatefile.WriteExclusive(other, []byte(token+"\n")) != nil {
		t.Fatal("private files")
	}
	for i, item := range []delivery.DeadItem{page.Items[0], next.Items[0]} {
		name := filepath.Join(root, fmt.Sprintf("isolated-%d.agent.age", i))
		archive := []string{"archive", "--state-dir", dir, "--item", item.Ref, "--archive", name, "--key", key}
		run(false, "archive", "--state-dir", dir, "--item", item.Ref, "--archive", filepath.Join(dir, "inside.agent.age"), "--key", key)
		var receipt, verified struct {
			Ref    string `json:"ref"`
			Digest string `json:"archive_sha256"`
			Status string `json:"status"`
		}
		if json.Unmarshal(run(true, archive...), &receipt) != nil || receipt.Status != "archived" || len(receipt.Digest) != 64 || receipt.Ref != item.Ref {
			t.Fatal("archive receipt")
		}
		run(false, archive...)
		sealed, err := os.ReadFile(name)
		if err != nil || !bytes.HasPrefix(sealed, []byte("age-encryption.org/v1")) || bytes.Contains(sealed, []byte(action.AgentID)) || bytes.Contains(sealed, damaged) {
			t.Fatal("expected age ciphertext")
		}
		if json.Unmarshal(run(true, "verify", "--archive", name, "--key", key), &verified) != nil || verified.Status != "verified" || verified.Ref != item.Ref || verified.Digest != receipt.Digest {
			t.Fatal("standalone verification")
		}
		resolve := func(decision, digest, approval string, ok bool) {
			t.Helper()
			run(ok, "resolve", "--state-dir", dir, "--item", item.Ref, "--archive", name, "--key", key, "--confirm-sha256", digest, "--approval-file", approval, "--decision", decision)
		}
		resolve("retire", receipt.Digest, other, false)
		resolve("retire", strings.Repeat("z", 64), approval, false)
		if item.Reason == "stored_payload_invalid" {
			pass, err := snapshotPassphrase(key)
			if err != nil {
				t.Fatal(err)
			}
			exact, _, err := readDeadArchive(name, pass)
			var doc struct {
				Original struct {
					Payload []byte `json:"payload"`
				} `json:"original"`
			}
			if err != nil || json.Unmarshal(exact, &doc) != nil || !bytes.Equal(doc.Original.Payload, damaged) {
				t.Fatal("damaged bytes not recoverable")
			}
			resolve("requeue", receipt.Digest, approval, false)
			resolve("retire", strings.Repeat("0", 64), approval, false)
			resolve("retire", receipt.Digest, approval, true)
			sealed[len(sealed)-1] ^= 1
			if err = os.WriteFile(name, sealed, 0600); err != nil {
				t.Fatal(err)
			}
			run(false, "verify", "--archive", name, "--key", key)
		} else {
			if !item.Candidate {
				t.Fatal("missing local proof")
			}
			resolve("requeue", receipt.Digest, approval, false)
			approved.Store(true)
			resolve("requeue", receipt.Digest, approval, true)
			resolve("requeue", receipt.Digest, approval, false)
		}
	}
	if checks.Load() != 2 || deliveries.Load() != 1 {
		t.Fatal("unexpected network on resolution", checks.Load(), deliveries.Load())
	}
	var audits delivery.ReviewPage
	if json.Unmarshal(run(true, "audit", "--state-dir", dir), &audits) != nil || len(audits.Entries) < 4 {
		t.Fatal("missing receipts")
	}
	if err = gateway.Synchronize(ctx); err != nil || deliveries.Load() != 2 || checks.Load() != 3 {
		t.Fatal("delivery after requeue", err)
	}
	if !gateway.Healthy() {
		t.Fatal("healthy queue not restored")
	}
	if err = gateway.Outbox.Put(ctx, action); !errors.Is(err, delivery.ErrAgentEventConflict) {
		t.Fatal("duplicate submitted after accepted review")
	}
	if json.Unmarshal(run(true, "audit", "--state-dir", dir), &audits) != nil || len(audits.Entries) != 5 || audits.Entries[4].Action != "accepted" {
		t.Fatal("missing final acceptance receipt")
	}
}

func TestAgentDeadletterPreflightRejectsAmbiguousResults(t *testing.T) {
	id := uuid.NewString()
	var reply atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch reply.Load() {
		case 0:
			w.Header().Set("Location", "/other")
			w.WriteHeader(302)
		case 1:
			w.WriteHeader(403)
		case 2:
			io.WriteString(w, `{"status":"eligible","event_id":"other"}`)
		case 3:
			fmt.Fprintf(w, `{"status":"eligible","event_id":"%s","event_id":"%s"}`, id, id)
		case 4:
			fmt.Fprintf(w, `{"status":"eligible","event_id":"%s","extra":"field"}`, id)
		case 5:
			w.WriteHeader(201)
			fmt.Fprintf(w, `{"status":"eligible","event_id":"%s"}`, id)
		case 6:
			io.WriteString(w, strings.Repeat(" ", 1025))
		}
	}))
	defer hub.Close()
	cfg := config.Defaults()
	cfg.ControlURL = hub.URL
	cfg.ControlAllowHTTP = true
	for i := range 7 {
		reply.Store(int32(i))
		if agentgateway.ReviewPreflight(t.Context(), cfg, id, model.Epoch(time.Now())) == nil {
			t.Fatal("ambiguous confirmation", i)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if agentgateway.ReviewPreflight(ctx, cfg, id, model.Epoch(time.Now())) == nil {
		t.Fatal("canceled preflight")
	}
}
