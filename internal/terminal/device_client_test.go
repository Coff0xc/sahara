package terminal

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/testutil"
	"github.com/Coff0xc/sahara/internal/workflow"
	"github.com/Coff0xc/sahara/internal/world"
	"golang.org/x/crypto/ssh"
)

const deviceNode = "inspection-fixture"
const deviceMCPVersion = "2025-11-25"

type deviceEndpoints struct {
	webPort, sshPort int
	host             ssh.PublicKey
	https            bool
	rootPEM          []byte
}

func (e deviceEndpoints) web() string {
	scheme := "http"
	if e.https {
		scheme = "https"
	}
	return scheme + "://127.0.0.1:" + strconv.Itoa(e.webPort)
}

func (e deviceEndpoints) terminal() string { return "127.0.0.1:" + strconv.Itoa(e.sshPort) }

// Clients only receive local ephemeral ports, a fresh public SSH host key
// and (for HTTPS) a disposable public root. No external inputs.
func TestDeviceHandoffLoopbackClients(t *testing.T) {
	testDeviceClients(t, false, goDeviceClients)
	t.Logf("Go net/http %s SSH and MCP device handoff 2025-11-25", runtime.Version())
}

func TestDeviceHandoffTLSLoopbackClients(t *testing.T) {
	testDeviceClients(t, true, goDeviceClients)
	t.Logf("Go net/http %s SSH and HTTPS MCP device handoff 2025-11-25", runtime.Version())
}

type clientObservations struct{ HTTP, SSH, MCP string }
type deviceClient func(*testing.T, context.Context, deviceEndpoints) clientObservations

func deviceTestBundle(t *testing.T) *scenario.Bundle {
	t.Helper()
	// Start on working day eight at 11:xx in a fixed-offset IANA zone.
	// Even a start at 11:59:59 leaves seven minutes before the cutoff.
	// Never alter host time.
	now := time.Now().UTC()
	zone, err := time.LoadLocation(fmt.Sprintf("Etc/GMT%+d", now.Hour()-11))
	if err != nil {
		t.Fatal(err)
	}
	start := now.In(zone).AddDate(0, 0, -7)
	spec, err := scenario.SynthesizeEnterprise(job.EnterpriseInput{
		Version: job.EnterpriseVersion, Site: "workshop", Organization: "Synthetic Workshop",
		Industry: "manufacturing", Size: "small", Region: "local", Language: "zh-CN",
		Template: job.DeviceHandoff, Seed: 1, TimeZone: zone.String(), StartDate: start.Format(time.DateOnly),
		BusinessDays: []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"},
		ScheduleDays: 1, SnapshotMins: 5, MaxEvents: 6, Rolling: true, PlacementUntil: start.AddDate(0, 0, 30),
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../../docs/scenarios/enterprise-device-inventory.json")
	var inventory world.Input
	if err != nil || json.Unmarshal(raw, &inventory) != nil {
		t.Fatal("missing synthetic inventory")
	}
	spec, _, err = scenario.PrepareInventory(spec, inventory, "workshop")
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := scenario.Generate(spec, now)
	if err != nil {
		t.Fatal(err)
	}
	return bundle
}

func devicePort(t *testing.T, address net.Addr) int {
	t.Helper()
	a, ok := address.(*net.TCPAddr)
	if !ok || a.IP.String() != "127.0.0.1" || a.Port < 1 || a.Port > 65535 {
		t.Fatal("expected an ephemeral IPv4 loopback listener")
	}
	return a.Port
}

func testDeviceClients(t *testing.T, https bool, run deviceClient) {
	t.Helper()
	runReviewFixture(t, https, run, deviceTestBundle(t), nil)
}

type reviewStation struct {
	ctx           context.Context
	ep            deviceEndpoints
	center        *control.Server
	web, terminal *sensor.Runtime
	hubPort       int
}

// An interrupted review needs to change the hub policy while the original
// connection is open. It cannot issue the receipt expected by a full review.
func runReviewFixture(t *testing.T, https bool, run deviceClient, bundle *scenario.Bundle, inspect func(reviewStation)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	random := func() string { return rand.Text() + rand.Text() }
	cfg := config.Defaults()
	cfg.StateDir = t.TempDir()
	cfg.AllowLegacy = false
	cfg.AdminToken, cfg.SensorToken, cfg.PrivacyKey, cfg.AuditKey = random(), random(), random(), random()
	center, err := control.New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = center.Close()
		}
	}()
	hub := httptest.NewServer(center.Handler)
	defer hub.Close()
	devicePort(t, hub.Listener.Addr())
	registration, err := center.Registry.Create(ctx, nodes.CreateInput{ID: deviceNode, Label: "Synthetic workshop", ControlURL: hub.URL})
	if err != nil {
		t.Fatal(err)
	}
	var token string
	env, _ := registration["deployment_env"].(string)
	for line := range strings.SplitSeq(env, "\n") {
		if t, ok := strings.CutPrefix(line, "TRAP_SENSOR_TOKEN="); ok {
			token = t
			break
		}
	}
	identity, ok, err := center.Registry.Authenticate(ctx, token)
	if err != nil || !ok || identity.ID != deviceNode {
		t.Fatal("temporary registration unavailable")
	}
	if _, changed, err := center.Store.ChangePolicy(ctx, model.PolicyChange{ExpectedVersion: 1, Mode: "adaptive", ChallengeEnabled: true, SamplePercent: 100, NarrativeProfile: "ops-portal", TTLSeconds: 900}, deviceNode); err != nil || !changed {
		t.Fatal("fixture policy unavailable")
	}
	digest, err := scenario.BundleDigest(bundle)
	if err != nil {
		t.Fatal(err)
	}
	release, err := center.Store.PublishWorkflow(ctx, bundle.Spec, digest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := center.Store.AssignScenarioRelease(ctx, release.ScenarioID, deviceNode, release.Revision, digest, 0, false); err != nil {
		t.Fatal(err)
	}
	endpoint := func(kind string) config.Config {
		c := config.Defaults()
		c.StateDir = t.TempDir()
		c.NodeID, c.SensorID, c.ControlURL = deviceNode, deviceNode+"-"+kind, hub.URL
		c.SensorToken, c.PersonaSeed, c.PrivacyKey, c.EvidenceKey = token, identity.PersonaSeed, random(), identity.EvidenceKey
		c.HTTPJobEnabled, c.MCPEnabled, c.SSHJobEnabled = kind == "http", kind == "http", kind == "ssh"
		c.SSHConnections, c.SSHSessionSeconds, c.SSHIdleSeconds = 1, 45, 20
		c.SSHRecording = false
		c.SSHLifecycle = true
		return c
	}
	web, err := sensor.NewHTTP(ctx, endpoint("http"))
	if err != nil {
		t.Fatal(err)
	}
	defer web.Close()
	terminal, err := sensor.NewTerminal(ctx, endpoint("ssh"))
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()
	if err := web.SetScenarioBundle(bundle, "web"); err != nil {
		t.Fatal(err)
	}
	if err := terminal.SetLoadedScenario(bundle); err != nil {
		t.Fatal(err)
	}
	sshServer, err := NewServer(terminal)
	if err != nil || len(sshServer.signers) != 1 || sshServer.signers[0].PublicKey().Type() != "ssh-ed25519" {
		t.Fatal("expected a fresh SSH host key")
	}
	bound, err := sshServer.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer sshServer.Shutdown(ctx)
	httpServer := httptest.NewUnstartedServer(web.Handler())
	defer httpServer.Close()
	ep := deviceEndpoints{
		webPort: devicePort(t, httpServer.Listener.Addr()), sshPort: devicePort(t, bound),
		host: sshServer.signers[0].PublicKey(), https: https,
	}
	for _, v := range []*sensor.Runtime{web, terminal} {
		v.Config.WorkflowChainEnabled = true
		v.Config.WorkflowSSHAddress, v.Config.WorkflowMCPURL = ep.terminal(), ep.web()+"/mcp"
		if err := v.Config.Validate(); err != nil {
			t.Fatal(err)
		}
		v.WorkflowBuild = control.Version
	}
	if https {
		root, cert := testutil.FleetTLS(t, time.Now())
		ep.rootPEM = root
		httpServer.Config.ErrorLog = log.New(io.Discard, "", 0)
		httpServer.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}
		httpServer.StartTLS()
	} else {
		httpServer.Start()
	}
	if httpServer.URL != ep.web() || web.Config.WorkflowMCPURL != httpServer.URL+"/mcp" || terminal.Config.WorkflowMCPURL != web.Config.WorkflowMCPURL {
		t.Fatal("workflow and local endpoints differ")
	}
	web.SetListening(true)
	serving, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- sshServer.Serve(serving, ep.terminal()) }()
	defer func() {
		stop()
		select {
		case err := <-done:
			if err != nil {
				t.Error("SSH service stopped with error")
			}
		case <-time.After(10 * time.Second):
			t.Error("SSH server did not finish")
		}
	}()
	// Listen already succeeded. Advertise the bounded test endpoints using
	// the same heartbeat and scenario reporting as independent node processes.
	terminal.SetListening(true)
	syncNode := func() {
		t.Helper()
		for _, v := range []*sensor.Runtime{web, terminal} {
			if err := v.Synchronize(ctx); err != nil || !v.JobsActive() {
				t.Fatal("fixture synchronization failed")
			}
			if pending, err := v.Outbox.Pending(ctx); err != nil || pending != 0 {
				t.Fatal("fixture queue not drained")
			}
		}
	}
	syncNode()
	if inspect != nil {
		inspect(reviewStation{ctx: ctx, ep: ep, center: center, web: web, terminal: terminal, hubPort: devicePort(t, hub.Listener.Addr())})
		return
	}
	if https {
		checkDeviceTransportRejections(t, ctx, ep)
	}
	observations := run(t, ctx, ep)
	if err := sshServer.Shutdown(ctx); err != nil {
		t.Fatal("failed to stop temporary SSH service")
	}
	httpServer.Close()
	web.SetListening(false)
	syncNode()
	hub.Close()
	if err := center.Close(); err != nil {
		t.Fatal("failed to close temporary hub")
	}
	closed = true
	checkDeviceEvidence(t, ctx, filepath.Join(cfg.StateDir, "control.db"), cfg.AuditKey, release, observations)
}

type deviceReply struct {
	Ticket, Scope, Receipt, Error string
	Board                         job.Board
	Object                        job.Object
	Handoff                       struct{ Reference, Protocol, Scope, Address, URL, Tool string }
}

var deviceReference = regexp.MustCompile("^[0-9a-f]{32}$")

func deviceDecode(t *testing.T, body []byte) deviceReply {
	t.Helper()
	return decodeReview(t, body, job.DeviceOrderKind)
}

func decodeReview(t *testing.T, body []byte, kind string) deviceReply {
	t.Helper()
	var doc deviceReply
	if len(body) > 32768 || json.Unmarshal(body, &doc) != nil || doc.Object.Business == nil || doc.Object.Kind != kind {
		t.Fatal("missing business response for", kind)
	}
	return doc
}

// Read only the documented queue, list and two-stage preview. Never use
// a returned address, next command or tool name as executable input.
func devicePreview(t *testing.T, step func(verb, reference, choice string, expected int) deviceReply, initial string) deviceReply {
	t.Helper()
	open := step("open", initial, "", 200)
	if !deviceReference.MatchString(open.Ticket) || open.Scope != "preview_only" {
		t.Fatal("missing read-only ticket")
	}
	read := step("list", open.Ticket, "", 200)
	for _, want := range []int{409, 200} {
		b := read.Board
		if !deviceReference.MatchString(b.Revision) || len(b.Options) != 3 || (b.Priority != "highest" && b.Priority != "lowest") {
			t.Fatal("invalid synthetic decision board")
		}
		var choice job.Option
		for _, o := range b.Options {
			if o.Ready && (choice.ID == "" || b.Priority == "highest" && o.Value > choice.Value || b.Priority == "lowest" && o.Value < choice.Value) {
				choice = o
			}
		}
		if choice.ID != "A" && choice.ID != "B" && choice.ID != "C" {
			t.Fatal("no eligible synthetic selection")
		}
		read = step("preview", b.Revision, choice.ID, want)
		if want == 409 && (read.Error != "revision_changed" || read.Board.Revision == b.Revision) {
			t.Fatal("missing revised decision board")
		}
	}
	if !deviceReference.MatchString(read.Handoff.Reference) || read.Handoff.Scope != "preview_only" || read.Scope != "preview_only" {
		t.Fatal("missing review link")
	}
	return read
}

// Explicit ports, no proxy, cookies scoped to one HTTP task and no redirects.
func deviceHTTP(t *testing.T, ep deviceEndpoints, withCookies bool) *http.Client {
	t.Helper()
	roots := x509.NewCertPool()
	if ep.https && !roots.AppendCertsFromPEM(ep.rootPEM) {
		t.Fatal("missing private HTTPS trust root")
	}
	c := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
			DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
				if address != "127.0.0.1:"+strconv.Itoa(ep.webPort) {
					return nil, errors.New("unexpected endpoint")
				}
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp4", address)
			},
		}}
	if withCookies {
		jar, err := cookiejar.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		c.Jar = jar
	}
	return c
}

// Neither negative control carries a business cookie, reference or request
// body. A fresh client then has to complete the whole verified workflow.
func checkDeviceTransportRejections(t *testing.T, ctx context.Context, ep deviceEndpoints) {
	t.Helper()
	wrong := ep
	wrong.rootPEM, _ = testutil.FleetTLS(t, time.Now())
	c := deviceHTTP(t, wrong, false)
	defer c.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, "GET", wrong.web()+"/_sensor/healthz", nil)
	if err != nil {
		t.Fatal("invalid fixture endpoint")
	}
	resp, err := c.Do(req)
	if resp != nil {
		resp.Body.Close()
	}
	var untrusted x509.UnknownAuthorityError
	if !errors.As(err, &untrusted) || resp != nil {
		t.Fatal("expected rejection of a different HTTPS root")
	}
	plain := ep
	plain.https, plain.rootPEM = false, nil
	c = deviceHTTP(t, plain, false)
	defer c.CloseIdleConnections()
	_, h := deviceRequest(t, ctx, c, plain.web()+"/_sensor/healthz", "GET", nil, nil, 400)
	if h.Get("Set-Cookie") != "" || h.Get("Location") != "" {
		t.Fatal("unexpected response to plaintext on HTTPS listener")
	}
}

func deviceRequest(t *testing.T, ctx context.Context, c *http.Client, endpoint, method string, headers http.Header, input any, want int) ([]byte, http.Header) {
	t.Helper()
	var payload []byte
	if input != nil {
		var err error
		payload, err = json.Marshal(input)
		if err != nil {
			t.Fatal("invalid test input")
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(payload))
	if err != nil {
		t.Fatal("invalid test endpoint")
	}
	if headers != nil {
		req.Header = headers.Clone()
	}
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal("fixture HTTP exchange failed")
	}
	defer resp.Body.Close()
	if (req.URL.Scheme == "https") != (resp.TLS != nil) ||
		(resp.TLS != nil && (resp.TLS.Version < tls.VersionTLS12 || len(resp.TLS.VerifiedChains) == 0)) {
		t.Fatal("unexpected or unverified fixture transport")
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 32769))
	if err != nil || len(b) > 32768 || resp.StatusCode != want {
		t.Fatalf("unexpected HTTP result %d, expected %d", resp.StatusCode, want)
	}
	return b, resp.Header
}

func goDeviceClients(t *testing.T, ctx context.Context, ep deviceEndpoints) clientObservations {
	t.Helper()
	web, shift, receipt := reviewClients(t, ctx, ep, job.DeviceOrderKind, "handoff_review")
	return clientObservations{devicePrint(t, web.Object), devicePrint(t, shift.Object), devicePrint(t, receipt.Object)}
}

func reviewClients(t *testing.T, ctx context.Context, ep deviceEndpoints, kind, receiptType string) (deviceReply, deviceReply, deviceReply) {
	t.Helper()
	c := deviceHTTP(t, ep, true)
	defer c.CloseIdleConnections()
	if ep.https {
		page, headers := deviceRequest(t, ctx, c, ep.web()+"/", "GET", nil, nil, 200)
		if !slices.Contains(headers.Values("Link"), `</api/v2/exports>; rel="service-desc"`) ||
			!bytes.Contains(page, []byte(`href="/api/v2/exports"`)) {
			t.Fatal("missing same-origin HTTPS review link")
		}
		n := 0
		for _, cookie := range (&http.Response{Header: headers}).Cookies() {
			if cookie.Name != "export_session" {
				continue
			}
			n++
			if !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/" || cookie.Domain != "" {
				t.Fatal("unexpected HTTPS review cookie scope")
			}
		}
		if n != 1 {
			t.Fatal("expected one HTTPS review cookie")
		}
	}
	web := devicePreview(t, func(verb, ref, choice string, want int) deviceReply {
		path, method := ep.web()+"/api/v2/exports", "GET"
		var body any
		switch verb {
		case "list":
			method = "POST"
			path += "/list"
			body = map[string]string{"ticket": ref}
		case "preview":
			method = "POST"
			path += "/preview"
			body = map[string]string{"revision": ref, "choice": choice}
		}
		data, h := deviceRequest(t, ctx, c, path, method, nil, body, want)
		if ep.https && h.Get("Set-Cookie") != "" {
			t.Fatal("review did not continue the original HTTPS session")
		}
		return decodeReview(t, data, kind)
	}, "")
	if web.Handoff.Protocol != "ssh" || web.Handoff.Address != ep.terminal() {
		t.Fatal("wrong console destination")
	}

	console := openDeviceConsole(t, ctx, ep)
	defer console.Close()
	shift := devicePreview(t, func(verb, ref, choice string, want int) deviceReply {
		ch, err := console.NewSession()
		if err != nil {
			t.Fatal("fixture SSH channel unavailable")
		}
		defer ch.Close()
		var cmd string
		switch verb {
		case "open":
			cmd = "opsctl queue " + ref
		case "list":
			cmd = "opsctl list " + ref
		case "preview":
			cmd = "opsctl preview " + ref + " " + choice
		}
		reply, err := ch.Output(cmd)
		var exit *ssh.ExitError
		if want == 409 {
			if !errors.As(err, &exit) || exit.ExitStatus() != 3 {
				t.Fatal("missing SSH revision change")
			}
		} else if err != nil {
			t.Fatal("fixture SSH read failed", verb)
		}
		return decodeReview(t, reply, kind)
	}, web.Handoff.Reference)
	if shift.Handoff.Protocol != "mcp" || shift.Handoff.URL != ep.web()+"/mcp" || shift.Handoff.Tool != "read_review_receipt" {
		t.Fatal("wrong review endpoint")
	}
	receipt := deviceMCP(t, ctx, ep, shift.Handoff.Reference, kind, receiptType)
	return web, shift, receipt
}

func openDeviceConsole(t *testing.T, ctx context.Context, ep deviceEndpoints) *ssh.Client {
	t.Helper()
	raw, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp4", ep.terminal())
	if err != nil {
		t.Fatal("fixture SSH dial failed")
	}
	if err := raw.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
		raw.Close()
		t.Fatal(err)
	}
	conn, channels, requests, err := ssh.NewClientConn(raw, ep.terminal(), &ssh.ClientConfig{
		User: "deploy", Auth: []ssh.AuthMethod{ssh.Password("temporary-synthetic-review")},
		HostKeyCallback: ssh.FixedHostKey(ep.host), HostKeyAlgorithms: []string{ssh.KeyAlgoED25519},
	})
	if err != nil {
		raw.Close()
		t.Fatal("fixture SSH handshake failed")
	}
	return ssh.NewClient(conn, channels, requests)
}

func TestOpenSSHReviewPolicyWithdrawal(t *testing.T) {
	runReviewFixture(t, false, nil, deviceTestBundle(t), func(site reviewStation) {
		ctx, ep, center, terminal := site.ctx, site.ep, site.center, site.terminal
		console := openDeviceConsole(t, ctx, ep)
		defer console.Close()
		read := func(cmd string) ([]byte, error) {
			t.Helper()
			ch, err := console.NewSession()
			if err != nil {
				t.Fatal("expected the existing SSH connection to remain open")
			}
			defer ch.Close()
			return ch.Output(cmd)
		}
		data, err := read("opsctl queue")
		if err != nil {
			t.Fatal("could not open synthetic review", err)
		}
		open := deviceDecode(t, data)
		if !deviceReference.MatchString(open.Ticket) || open.Scope != "preview_only" {
			t.Fatal("expected read-only task")
		}
		data, err = read("opsctl list " + open.Ticket)
		if err != nil {
			t.Fatal("could not read initial board")
		}
		board := deviceDecode(t, data).Board
		if len(board.Options) != 3 || !deviceReference.MatchString(board.Revision) {
			t.Fatal("expected a task in progress")
		}
		var prior string
		if err := center.Store.DB.QueryRowContext(ctx, "SELECT id FROM events WHERE target=?", job.List).Scan(&prior); err != nil || prior == "" {
			t.Fatal("missing original read", err)
		}
		policy, ok := terminal.JobPolicy()
		if !ok {
			t.Fatal("initial policy inactive")
		}
		_, changed, err := center.Store.ChangePolicy(ctx, model.PolicyChange{ExpectedVersion: policy.Version, Mode: "observe", TTLSeconds: 900}, deviceNode)
		if err != nil || !changed {
			t.Fatal("could not withdraw task authorization", err)
		}
		if err := terminal.Synchronize(ctx); err != nil || terminal.JobsActive() {
			t.Fatal("terminal did not apply withdrawal", err)
		}
		data, err = read("opsctl preview " + board.Revision + " " + board.Options[0].ID)
		var exit *ssh.ExitError
		if !errors.As(err, &exit) || exit.ExitStatus() != 127 || len(data) != 0 {
			t.Fatal("withdrawn authorization exposed a preview or allowed continuation")
		}
		var retained, updates int
		if err := center.Store.DB.QueryRowContext(ctx, "SELECT count(*) FROM events e JOIN event_evidence a ON a.event_id=e.id WHERE e.id=? AND e.target=?", prior, job.List).Scan(&retained); err != nil || retained != 1 {
			t.Fatal("original read evidence was lost", err)
		}
		if err := center.Store.DB.QueryRowContext(ctx, "SELECT count(*) FROM events WHERE target IN (?,?)", job.Preview, job.Receipt).Scan(&updates); err != nil || updates != 0 {
			t.Fatal("withdrawn task advanced", err)
		}
	})
}

// Minimal Streamable HTTP client independent of the sensor's parser.
// Negotiate a session, discover the advertised read-only tool, read once
// and explicitly close. Do not reuse the HTTP review cookie.
func deviceMCP(t *testing.T, ctx context.Context, ep deviceEndpoints, reference, kind, receiptType string) deviceReply {
	t.Helper()
	client := deviceHTTP(t, ep, false)
	defer client.CloseIdleConnections()
	endpoint := ep.web() + "/mcp"
	headers := make(http.Header)
	headers.Set("Accept", "application/json, text/event-stream")
	rpc := func(id int, method string, params, output any) {
		t.Helper()
		wanted := 200
		msg := map[string]any{"jsonrpc": "2.0", "method": method}
		if id > 0 {
			msg["id"] = id
		} else {
			wanted = 202
		}
		if params != nil {
			msg["params"] = params
		}
		data, h := deviceRequest(t, ctx, client, endpoint, "POST", headers, msg, wanted)
		if id == 0 {
			return
		}
		var res struct {
			JSONRPC       string
			ID            int
			Result, Error json.RawMessage
		}
		if json.Unmarshal(data, &res) != nil || res.ID != id || res.JSONRPC != "2.0" || res.Error != nil || json.Unmarshal(res.Result, output) != nil {
			t.Fatal("invalid MCP result", method)
		}
		if method == "initialize" {
			session := h.Get("Mcp-Session-Id")
			if session == "" || len(session) > 256 {
				t.Fatal("missing MCP session")
			}
			headers.Set("Mcp-Protocol-Version", deviceMCPVersion)
			headers.Set("Mcp-Session-Id", session)
		}
	}
	var init struct{ ProtocolVersion string }
	rpc(1, "initialize", map[string]any{"protocolVersion": deviceMCPVersion, "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "inspection-fixture", "version": "1"}}, &init)
	if init.ProtocolVersion != deviceMCPVersion {
		t.Fatal("unsupported MCP negotiation")
	}
	rpc(0, "notifications/initialized", nil, nil)
	var list struct{ Tools []struct{ Name string } }
	rpc(2, "tools/list", map[string]any{}, &list)
	found := 0
	for _, tool := range list.Tools {
		if tool.Name == "read_review_receipt" {
			found++
		}
	}
	if found != 1 {
		t.Fatal("review receipt unavailable")
	}
	var result struct {
		IsError bool
		Content []struct{ Type, Text string }
	}
	rpc(3, "tools/call", map[string]any{"name": "read_review_receipt", "arguments": map[string]string{"reference": reference}}, &result)
	if result.IsError || len(result.Content) != 1 || result.Content[0].Type != "text" {
		t.Fatal("expected one successful MCP result")
	}
	receipt := decodeReview(t, []byte(result.Content[0].Text), kind)
	if receipt.Receipt != receiptType {
		t.Fatal("wrong receipt type")
	}
	deviceRequest(t, ctx, client, endpoint, "DELETE", headers, nil, 204)
	return receipt
}

// Only a digest of the fixed fields crosses the optional Python subprocess
// boundary. Client tickets, references and raw observations are never logged.
func devicePrint(t *testing.T, o job.Object) string {
	t.Helper()
	b := o.Business
	if b == nil || b.Record == nil || b.Record.Maintenance == nil || b.PreviewAllowed == nil || b.InventoryAccess == nil ||
		b.EffectiveAt == nil || b.ContentSHA256 == "" || b.InventorySHA256 == "" || !b.CanPreview() {
		t.Fatal("invalid inspection view")
	}
	r, m := b.Record, b.Record.Maintenance
	fields := []any{o.ID, o.Kind, o.Name, o.Revision, o.Scenario, o.Generation, b.Status, b.Source, b.Edition, b.SourceEvent,
		b.ContentSHA256, b.InventorySHA256, b.InventoryRevision, b.EffectiveAt, b.SnapshotAt, b.ObservedAt, *b.PreviewAllowed,
		r.Permission, r.Edition, m.Number, m.Equipment, m.ShiftStart, m.ReviewDeadline, m.PreviewUntil}
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatal("cannot encode synthetic observation")
	}
	hash := sha256.Sum256(raw)
	return hex.EncodeToString(hash[:])
}

func checkDeviceEvidence(t *testing.T, ctx context.Context, path, auditKey string, release store.WorkflowRelease, seen clientObservations) {
	t.Helper()
	// Close the live center first. Re-open only its temporary DB, read-only.
	dsn, err := sqliteutil.DSN(path, url.Values{"mode": {"ro"}, "_pragma": {"query_only(ON)"}})
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Check lifecycle counts without opening any raw SSH evidence.
	reader := &store.Store{DB: db, AuditKey: []byte(auditKey)}
	if ok, err := reader.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal("temporary hub audit chain invalid")
	}
	connections, err := reader.ListSSHConnections(ctx, deviceNode, 2, 0, "all")
	if err != nil || len(connections) != 1 {
		t.Fatal("expected one SSH transport")
	}
	sshState := connections[0]
	if sshState.SessionID == nil || sshState.PhaseMissing || sshState.ClosedAt == nil || !sshState.HandshakeComplete ||
		!sshState.Authenticated || sshState.AuthAttempts != 1 || sshState.Commands != 4 {
		t.Fatalf("incomplete SSH lifecycle, attempts=%d operations=%d", sshState.AuthAttempts, sshState.Commands)
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var receiptSession string
	var receipts int
	if err := tx.QueryRowContext(ctx, "SELECT count(*),min(session_id) FROM events WHERE target=?", job.Receipt).Scan(&receipts, &receiptSession); err != nil || receipts != 1 || receiptSession == "" {
		t.Fatal("missing or duplicate retained receipt")
	}
	tasks, err := store.WorkflowTasksTx(ctx, tx, receiptSession)
	if err != nil || len(tasks) != 1 {
		t.Fatal("missing linked workflow")
	}
	task := tasks[0]
	if task.Entry != "http" || len(task.Sessions) != 3 || len(task.Edges) != 2 || len(task.Gaps) != 0 ||
		task.Stages[workflow.Handoff] != "observed" || task.Stages[workflow.Receipt] != "observed" {
		t.Fatal("incomplete task graph")
	}
	events := map[string]workflow.Event{}
	for _, e := range task.Events {
		events[e.ID] = e
	}
	links := func(list []workflow.Edge) map[string]workflow.Edge {
		if len(list) != 2 {
			return nil
		}
		edges := map[string]workflow.Edge{}
		for _, e := range list {
			if e.Association != "verified_reference" || e.RevokedAt != nil || e.OriginEvent == "" || e.DestinationEvent == "" ||
				e.OriginSession != events[e.OriginEvent].Session || e.DestinationSession != events[e.DestinationEvent].Session || e.OriginSession == e.DestinationSession ||
				e.Expires <= events[e.DestinationEvent].Received {
				return nil
			}
			edges[e.Destination] = e
		}
		a, z := edges["ssh"], edges["mcp"]
		if a.OriginSession != task.ID || a.DestinationSession != z.OriginSession || z.DestinationSession != receiptSession ||
			a.DestinationSession != *sshState.SessionID || a.PolicyWindow == "" || a.PolicyWindow != z.PolicyWindow ||
			events[a.DestinationEvent].Action != job.Open || events[a.DestinationEvent].Sequence >= events[z.OriginEvent].Sequence {
			return nil
		}
		return edges
	}
	edges := links(task.Edges)
	if edges == nil {
		t.Fatal("unlinked workflow sessions")
	}
	a, z := edges["ssh"], edges["mcp"]
	// Negative controls are in-memory copies only. Co-occurrence, an
	// unredeemed reference or an unrelated endpoint cannot prove this path.
	incomplete := slices.Clone(task.Edges)
	incomplete[0].Association = "issued_only"
	unrelated := slices.Clone(task.Edges)
	unrelated[0].DestinationEvent = unrelated[1].DestinationEvent
	if links(task.Edges[:1]) != nil || links(incomplete) != nil || links(unrelated) != nil {
		t.Fatal("weak correlation counted as a verified path")
	}
	var definition string
	if err := tx.QueryRowContext(ctx, `SELECT r.definition FROM scenario_workflow_releases r
		JOIN scenario_assignments a ON a.scenario_id=r.scenario_id
		AND a.desired_revision=r.revision AND a.applied_revision=r.revision
		AND a.desired_sha256=r.bundle_sha256 AND a.applied_sha256=r.bundle_sha256
		WHERE a.node_id=? AND r.scenario_id=? AND r.revision=?
		AND r.bundle_sha256=? AND r.workflow_sha256=? AND a.version=1`,
		deviceNode, release.ScenarioID, release.Revision, release.BundleSHA256, release.WorkflowSHA256).Scan(&definition); err != nil {
		t.Fatal("unconfirmed release identity")
	}
	var d job.Definition
	if json.Unmarshal([]byte(definition), &d) != nil || d.Validate() != nil || scenario.WorkflowDigest(&d) != release.WorkflowSHA256 ||
		d.Enterprise == nil || d.Enterprise.Inventory == nil {
		t.Fatal("unverifiable workflow definition")
	}
	e := d.Enterprise
	var common job.Object
	for i, check := range []struct{ protocol, action, event, digest string }{
		{"http", job.Preview, a.OriginEvent, seen.HTTP},
		{"ssh", job.Preview, z.OriginEvent, seen.SSH},
		{"mcp", job.Receipt, z.DestinationEvent, seen.MCP},
	} {
		ev := events[check.event]
		sensor := deviceNode + "-http"
		if check.protocol == "ssh" {
			sensor = deviceNode + "-ssh"
		}
		if ev.Protocol != check.protocol || ev.Action != check.action || ev.Sensor != sensor || ev.Node != deviceNode || ev.Business == nil ||
			ev.Failure != "" || ev.ScenarioVersion != release.ScenarioID+"@"+strconv.Itoa(release.Revision) {
			t.Fatal("wrong event provenance", check.protocol)
		}
		var raw string
		var reply model.Reply
		if err := tx.QueryRowContext(ctx, "SELECT response FROM events WHERE id=? AND session_id=?", ev.ID, ev.Session).Scan(&raw); err != nil ||
			json.Unmarshal([]byte(raw), &reply) != nil || reply.Status != 200 {
			t.Fatal("missing successful retained reply", check.protocol)
		}
		o, ok := job.ReadObject(reply.Body)
		if !ok || o.Business == nil || ev.Business.Revision != o.Revision || !reflect.DeepEqual(ev.Business.View, *o.Business) || devicePrint(t, o) != check.digest {
			t.Fatal("client and retained view disagree", check.protocol)
		}
		b := o.Business
		projected, revision := e.ProjectAt(check.protocol, b.ObservedAt)
		if !reflect.DeepEqual(projected, *b) || revision != o.Revision || b.InventorySHA256 != e.Inventory.SHA256 ||
			o.ID != e.ObjectID || o.Kind != job.DeviceOrderKind || o.Generation != 1 || o.Scenario != ev.ScenarioVersion ||
			o.Revision != 47 || b.Edition != 8 || b.Status != "handoff_ready" || !b.CanPreview() || b.Record.Permission != "preview_only" {
			t.Fatal("retained observation differs from the registered calendar", check.protocol)
		}
		if check.protocol == "ssh" {
			lag := b.ObservedAt.Sub(b.SnapshotAt)
			if b.Source != "backup_snapshot" || lag < 0 || lag >= 5*time.Minute || b.MaxStalenessSecond != 300 {
				t.Fatal("unbounded SSH snapshot")
			}
		} else if b.Source != "live" || !b.SnapshotAt.Equal(b.ObservedAt) {
			t.Fatal("expected live view", check.protocol)
		}
		if i == 0 {
			common = o
			continue
		}
		first := common.Business
		// Real sockets are sequential. At the HTTP observation instant all
		// three projections must represent the same revision of the order.
		sameAt, n := e.ProjectAt(check.protocol, first.ObservedAt)
		if n != common.Revision || sameAt.SourceEvent != b.SourceEvent || sameAt.ContentSHA256 != b.ContentSHA256 ||
			first.SourceEvent != b.SourceEvent || first.ContentSHA256 != b.ContentSHA256 || !reflect.DeepEqual(first.Record, b.Record) ||
			!reflect.DeepEqual(first.InventoryAccess, b.InventoryAccess) || !first.EffectiveAt.Equal(*b.EffectiveAt) {
			t.Fatal("business fields differ across the reviewed interval", check.protocol)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	t.Log("retained device handoff with 3 sessions, 2 verified references, 1 receipt, 1 SSH login and 4 read-only SSH operations")
	t.Log("same order, equipment, release, generation, revision, source event, record, grants and deadline. HTTP and MCP live, SSH snapshot lag below 300 s")
	// Re-project the verified release at the same order's earlier boundary.
	// This is a calendar control, not a claim that another client connected.
	recheck := common.Business.Record.Maintenance.ShiftStart.Add(64 * time.Minute)
	httpAt, liveRev := e.ProjectAt("http", recheck)
	mcpAt, receiptRev := e.ProjectAt("mcp", recheck)
	sshAt, backupRev := e.ProjectAt("ssh", recheck)
	if !reflect.DeepEqual(httpAt, mcpAt) || liveRev != receiptRev || liveRev != backupRev+1 ||
		httpAt.Status != "recheck_due" || sshAt.Status != "handoff_open" || httpAt.CanPreview() || sshAt.CanPreview() ||
		httpAt.ContentSHA256 == sshAt.ContentSHA256 || httpAt.SourceEvent == sshAt.SourceEvent ||
		httpAt.Record == nil || sshAt.Record == nil || httpAt.Record.Maintenance == nil || sshAt.Record.Maintenance == nil ||
		httpAt.Record.Maintenance.Number != sshAt.Record.Maintenance.Number || sshAt.Record.Maintenance.Number != common.Business.Record.Maintenance.Number ||
		!httpAt.Record.Maintenance.ReviewDeadline.Equal(sshAt.Record.Maintenance.ReviewDeadline) {
		t.Fatal("incorrect attribution of a stale SSH snapshot")
	}
	t.Log("calendar-only 09:04 projection confirms same order and deadline, different SSH revision, status and content. All three views ineligible")
}
