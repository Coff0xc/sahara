package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/Coff0xc/sahara/internal/store"
)

func setupAutoFixture(t *testing.T) (setupAutoResult, string) {
	t.Helper()
	for _, key := range []string{"TRAP_AIDECOY_DATABASE", "TRAP_AIDECOY_GATEWAY", "TRAP_AIDECOY_EVIDENCE_KEY"} {
		t.Setenv(key, "")
	}
	t.Setenv("TRAP_ADMIN_TOKEN", "SYNTHETIC-PRIVATE-DATA")
	t.Chdir(testPrivateParent(t))
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"setup-auto", "--json"}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	var got setupAutoResult
	if json.Unmarshal(out.Bytes(), &got) != nil || got.Started || got.Published || got.Draft != 1 || !strings.HasPrefix(got.NodeID, "lab-") || filepath.Base(got.Directory) != "sahara-"+got.NodeID || !slices.Equal(got.Services, control.InitialSwarmServices()) {
		t.Fatal("unexpected auto site report")
	}
	return got, out.String()
}

func TestSetupAutoOffline(t *testing.T) {
	got, report := setupAutoFixture(t)
	site, err := readLocalSite(got.Directory)
	if err != nil || site != got.localSite {
		t.Fatal("generated manifest mismatch")
	}
	for _, role := range localRoles {
		cfg, err := site.roleConfig(got.Directory, role)
		if err != nil || cfg.ControlURL != "http://"+site.address("control") || !strings.HasPrefix(site.address(role), "127.0.0.1:") {
			t.Fatal("invalid local-only profile")
		}
		for _, secret := range []string{cfg.AdminToken, cfg.ApproverToken, cfg.SensorToken, cfg.AuditKey, cfg.PrivacyKey, "SYNTHETIC-PRIVATE-DATA"} {
			if secret != "" && strings.Contains(report, secret) {
				t.Fatal("secret in report")
			}
		}
	}
	testDoctor(t, got.Directory, true)
	if err := Run(t.Context(), []string{"setup-auto", "--site", got.Directory, "--start-publish"}, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted existing site")
	}
	cfg, err := site.roleConfig(got.Directory, "control")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(t.Context(), filepath.Join(cfg.StateDir, "control.db"), cfg.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	history, draft, err := db.ReleaseHistory(t.Context(), "legacy:admin", 2)
	if err != nil || len(history) != 0 || draft == nil || draft.Draft != 1 || draft.Revision != 0 {
		t.Fatal("expected one private draft and no release")
	}
	var plan setupAutoPlan
	if json.Unmarshal(draft.Cards, &plan.Cards) != nil || !got.matches(plan, 0) {
		t.Fatal("draft lost its node binding")
	}
}

func TestSetupAutoRejectsUnsafeInputs(t *testing.T) {
	parent := testPrivateParent(t)
	root := filepath.Join(parent, "fresh")
	for _, args := range [][]string{{"--json", "--start-publish"}, {"--host", "0.0.0.0"}, {"--control-port", "80"}, {"extra"}} {
		if err := Run(t.Context(), append([]string{"setup-auto", "--site", root}, args...), io.Discard, io.Discard); err == nil {
			t.Fatal("accepted invalid options")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Run(ctx, []string{"setup-auto", "--site", root}, io.Discard, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation")
	}
	t.Setenv("TRAP_AIDECOY_GATEWAY", "external")
	if err := Run(t.Context(), []string{"setup-auto", "--site", root}, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted external environment")
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatal("invalid setup wrote files")
	}
}

type setupAutoTransport func(*http.Request) (*http.Response, error)

func (f setupAutoTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Only transport and listener state are fixtures. Registration, negotiation,
// release CAS, the probe's checks and the audit chain use the new site's data.
func TestSetupAutoControlReceipts(t *testing.T) {
	s, _ := setupAutoFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cfg, err := s.roleConfig(s.Directory, "control")
	if err != nil {
		t.Fatal(err)
	}
	hub, err := control.New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	hub.ManagedLocal = true
	node, err := s.roleConfig(s.Directory, "sensor")
	if err != nil {
		t.Fatal(err)
	}
	probe, err := sensor.NewHTTP(ctx, node)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	direct := setupAutoTransport(func(r *http.Request) (*http.Response, error) {
		r.RemoteAddr = "127.0.0.1:43210"
		w := httptest.NewRecorder()
		hub.Handler.ServeHTTP(w, r)
		return w.Result(), nil
	})
	probe.Client.Transport = direct
	if err := probe.Synchronize(ctx); err != nil {
		t.Fatal(err)
	}
	probe.WorkflowBuild = control.Version
	probe.SetListening(true)
	var writes int
	driver := setupAutoTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodGet {
			if err := probe.Synchronize(ctx); err != nil {
				t.Fatal(err)
			}
		} else {
			writes++
		}
		return direct.RoundTrip(r)
	})
	if err := s.publishPlan(ctx, driver, cfg.AdminToken, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	history, _, err := hub.Store.ReleaseHistory(ctx, "", 2)
	if err != nil || len(history) != 1 || history[0].Revision != 1 || writes != 1 {
		t.Fatal("expected one published revision")
	}
	if ok, err := hub.Store.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal("audit verification failed")
	}
}

// In-memory exchanges only. No supervisor, subprocess or listener is started.
func TestSetupAutoPublish(t *testing.T) {
	s := setupAutoResult{localSite: localSite{Control: 9100, NodeID: "lab-fixture"}, Services: control.InitialSwarmServices()}
	for _, mode := range []string{"ok", "approval", "forbidden", "unready", "other-node", "changed", "lost-ack", "wrong-receipt", "redirect"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			digest := strings.Repeat("a", 64)
			previews, writes, checks := 0, 0, 0
			tr := setupAutoTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Scheme != "http" || r.URL.Host != "127.0.0.1:9100" || r.URL.Path != "/api/v1/swarm" || r.Header.Get("Authorization") != "Bearer fixture" {
					t.Fatal("unexpected request")
				}
				w := httptest.NewRecorder()
				card := store.ReleaseCard{Node: s.NodeID, Generation: 1, Services: s.Services, Language: "auto", X: 64, Y: 64}
				p := setupAutoPreview{OK: true, Reason: "ok", Digest: digest, setupAutoPlan: setupAutoPlan{Cards: []store.ReleaseCard{card}}}
				switch {
				case r.Method == "GET" && r.URL.RawQuery == "view=auto":
					previews++
					switch mode {
					case "approval":
						p.OK = false
						p.Reason = "approval_required"
					case "forbidden":
						w.WriteHeader(403)
					case "redirect":
						w.Header().Set("Location", "https://invalid.example")
						w.WriteHeader(307)
					case "unready":
						p.OK = false
						p.Reason = "no_capacity"
						cancel()
					case "other-node":
						p.Cards[0].Node = "different"
					case "ok":
						if previews == 1 {
							p.OK = false
							p.Reason = "no_capacity"
						}
					}
				case r.Method == "PUT" && r.URL.RawQuery == "":
					writes++
					var change map[string]any
					if previews == 0 || json.NewDecoder(r.Body).Decode(&change) != nil || change["action"] != "auto" || change["confirm"] != true || change["plan_sha256"] != digest || change["expected"] != float64(0) || len(change) != 4 {
						t.Fatal("unexpected publish payload")
					}
					p.Revision = 1
					if mode == "changed" {
						w.WriteHeader(409)
					}
					if mode == "lost-ack" {
						return nil, io.ErrUnexpectedEOF
					}
				case r.Method == "GET" && r.URL.RawQuery == "light=1":
					checks++
					if writes != 1 {
						t.Fatal("receipt before publish")
					}
					p.Revision = 1
					if mode == "wrong-receipt" {
						p.Cards[0].Generation++
					}
					json.NewEncoder(w).Encode(map[string]any{"plan": p.setupAutoPlan, "ready": map[string]bool{s.NodeID: checks >= 2}})
					return w.Result(), nil
				default:
					t.Fatal("unrecognized request")
				}
				json.NewEncoder(w).Encode(p)
				return w.Result(), nil
			})
			err := s.publishPlan(ctx, tr, "fixture", time.Millisecond)
			if (mode == "ok") != (err == nil) {
				t.Fatalf("unexpected status %v", err)
			}
			if (mode == "approval" || mode == "forbidden") && !errors.Is(err, errSetupApproval) {
				t.Fatal("missing approval guidance")
			}
			want := 0
			if slices.Contains([]string{"ok", "changed", "lost-ack", "wrong-receipt"}, mode) {
				want = 1
			}
			if writes != want || (mode == "ok" && (checks != 2 || previews != 2)) {
				t.Fatalf("previews=%d writes=%d checks=%d", previews, writes, checks)
			}
		})
	}
}
