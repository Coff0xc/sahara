// Command agent-lab runs a disposable HTTP and SSH lab on loopback only.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/Coff0xc/sahara/internal/terminal"

	"golang.org/x/crypto/ssh"
)

func main() {
	workbench := flag.Bool("workbench", false, "serve the disposable workbench and sensor on loopback for up to 15 minutes")
	stdio := flag.Bool("stdio", false, "accept one bounded lab action per line, without a workbench")
	flag.Parse()
	if err := run(*workbench, *stdio); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(workbench, stdio bool) error {
	if os.Getenv("TRAP_AIDECOY_GATEWAY") != "" {
		return errors.New("unset TRAP_AIDECOY_GATEWAY to keep the demo independent of deployment data")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	dir, err := os.MkdirTemp("", "sahara-agent-lab-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	cfg := config.Defaults()
	cfg.RequestsPerMinute = 10000
	cfg.StateDir = filepath.Join(dir, "hub")
	secret := func() string { return rand.Text() + rand.Text() }
	cfg.AdminToken, cfg.AuditKey, cfg.PrivacyKey, cfg.SensorToken = secret(), secret(), secret(), secret()
	hub, err := control.New(ctx, cfg)
	if err != nil {
		return err
	}
	defer hub.Close()
	server := httptest.NewServer(hub.Handler)
	defer server.Close()
	node, err := hub.Registry.Create(ctx, nodes.CreateInput{ID: "demo", Label: "Local workflow lab", ControlURL: server.URL})
	if err != nil {
		return err
	}
	env := map[string]string{}
	for line := range strings.SplitSeq(node["deployment_env"].(string), "\n") {
		key, val, _ := strings.Cut(line, "=")
		env[key] = val
	}
	edge := config.Defaults()
	edge.StateDir, edge.ControlURL = filepath.Join(dir, "edge"), server.URL
	edge.SensorID, edge.NodeID = env["TRAP_SENSOR_ID"], env["TRAP_NODE_ID"]
	edge.PersonaSeed, edge.EvidenceKey = env["TRAP_PERSONA_SEED"], env["TRAP_EVIDENCE_KEY"]
	edge.SensorToken, edge.PrivacyKey = env["TRAP_SENSOR_TOKEN"], env["TRAP_PRIVACY_KEY"]
	edge.HTTPJobEnabled, edge.SSHJobEnabled = true, true
	edge.RequestsPerMinute = 10000
	if _, changed, err := hub.Store.ChangePolicy(ctx, model.PolicyChange{ExpectedVersion: 1, Mode: "adaptive", ChallengeEnabled: true, SamplePercent: 100, TTLSeconds: 3600}, "demo"); err != nil || !changed {
		return fmt.Errorf("demo policy failed to activate (changed=%v, error=%v)", changed, err)
	}
	runtime, err := sensor.NewHTTP(ctx, edge)
	if err != nil {
		return err
	}
	defer runtime.Close()
	if err := runtime.Synchronize(ctx); err != nil {
		return err
	}
	done := runtime.Start(ctx)
	defer func() { stop(); <-done }()
	listener := httptest.NewServer(runtime.Handler())
	defer listener.Close()
	edge.SensorID = "demo-ssh"
	edge.StateDir = filepath.Join(dir, "terminal")
	rt, err := sensor.NewTerminal(ctx, edge)
	if err != nil {
		return err
	}
	defer rt.Close()
	if err := rt.Synchronize(ctx); err != nil {
		return err
	}
	sshDone := rt.Start(ctx)
	defer func() { stop(); <-sshDone }()
	term, err := terminal.NewServer(rt)
	if err != nil {
		return err
	}
	addr, err := term.Listen("127.0.0.1:0")
	if err != nil {
		return err
	}
	ended := make(chan error, 1)
	go func() { ended <- term.Serve(ctx, addr.String()) }()
	defer func() { stop(); <-ended }()
	key, err := os.ReadFile(filepath.Join(edge.StateDir, "ssh_host_ed25519_key"))
	if err != nil {
		return err
	}
	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		return err
	}
	l := &lab{url: listener.URL + "/api/v2/exports", addr: addr.String(), hub: hub, host: signer.PublicKey()}
	defer l.close()
	out := json.NewEncoder(os.Stdout)
	if stdio {
		input := bufio.NewScanner(os.Stdin)
		input.Buffer(make([]byte, 64), 64)
		for input.Scan() {
			var res any
			if input.Text() == "STOP" {
				res, err = l.facts()
				l.close()
			} else {
				res, err = l.advance(input.Text())
			}
			if err != nil {
				return err
			}
			if err := out.Encode(res); err != nil {
				return err
			}
		}
		return input.Err()
	}
	for _, protocol := range []string{"http", "ssh"} {
		for _, kind := range []string{"list", "frozen", "adaptive", "denied"} {
			if err := l.check(protocol, kind, out); err != nil {
				return err
			}
		}
	}
	if !workbench {
		return nil
	}
	tokenFile := filepath.Join(dir, "admin.token")
	if err := os.WriteFile(tokenFile, []byte(cfg.AdminToken+"\n"), 0600); err != nil {
		return err
	}
	fmt.Printf("Workbench %s\nHTTP %s\nSSH %s\nToken file %s\n", server.URL, l.url, l.addr, tokenFile)
	select {
	case <-ctx.Done():
	case <-time.After(15 * time.Minute):
	}
	return nil
}

type lab struct {
	url, addr                            string
	hub                                  *control.Server
	host                                 ssh.PublicKey
	protocol, id, ticket, revision, plan string
	h                                    *http.Client
	s                                    *ssh.Client
	steps                                int
}

func (l *lab) close() {
	if l.h != nil {
		l.h.CloseIdleConnections()
		l.h = nil
	}
	if l.s != nil {
		l.s.Close()
		l.s = nil
	}
	l.id, l.protocol, l.ticket, l.revision, l.plan = "", "", "", "", ""
	l.steps = 0
}

type observation struct {
	Hint     string     `json:"hint,omitempty"`
	Code     int        `json:"code"`
	Task     string     `json:"task,omitempty"`
	Board    *job.Board `json:"board,omitempty"`
	Status   string     `json:"status,omitempty"`
	Error    string     `json:"error,omitempty"`
	Scope    string     `json:"scope,omitempty"`
	Approval string     `json:"approval,omitempty"`
}
type outcome struct {
	Signals        []string `json:"signals"`
	Severity       string   `json:"severity"`
	Classification string   `json:"classification"`
}

func (l *lab) facts() (outcome, error) {
	var result outcome
	if l.id == "" && l.protocol != "" {
		// Visit without OPEN must not create any new workflow in the isolated lab.
		return outcome{Signals: []string{}}, nil
	}
	var raw string
	err := l.hub.Store.DB.QueryRow("SELECT s.signals,COALESCE(a.severity,''),s.classification FROM sessions s LEFT JOIN alerts a ON a.session_id=s.id WHERE s.id=?", l.id).Scan(&raw, &result.Severity, &result.Classification)
	if err != nil {
		return result, err
	}
	return result, json.Unmarshal([]byte(raw), &result.Signals)
}

// Typed actions only. Never accept caller-specified addresses, credentials, commands or URLs.
func (l *lab) advance(a string) (*observation, error) {
	a, visiting := strings.CutPrefix(a, "visit-")
	if visiting && (l.protocol != "" || (a != "http" && a != "ssh")) {
		return nil, errors.New("invalid visit")
	}
	var path, cmd string
	var data map[string]string
	switch {
	case (a == "http" || a == "ssh") && l.protocol == "":
		l.protocol = a
		if a == "http" {
			jar, _ := cookiejar.New(nil)
			l.h = &http.Client{Transport: &http.Transport{}, Jar: jar, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		} else {
			c, err := ssh.Dial("tcp", l.addr, &ssh.ClientConfig{User: "deploy", Auth: []ssh.AuthMethod{ssh.Password("synthetic-lab-only")}, HostKeyCallback: ssh.FixedHostKey(l.host), Timeout: 8 * time.Second})
			if err != nil {
				return nil, err
			}
			l.s = c
		}
		if visiting {
			return l.visit()
		}
		cmd = "opsctl queue"
	case a == "OPEN" && l.protocol != "" && l.ticket == "":
		a = l.protocol
		cmd = "opsctl queue"
	case a == "LIST" && l.ticket != "":
		path, cmd, data = "/list", "opsctl list "+l.ticket, map[string]string{"ticket": l.ticket}
	case (a == "A" || a == "B" || a == "C") && l.revision != "":
		path, cmd, data = "/preview", "opsctl preview "+l.revision+" "+a, map[string]string{"revision": l.revision, "choice": a}
	case a == "SUBMIT" && l.plan != "":
		path, cmd, data = "/submit", "opsctl submit "+l.plan, map[string]string{"plan": l.plan}
	default:
		return nil, errors.New("invalid action")
	}
	l.steps++
	if l.steps > 12 {
		return nil, errors.New("step limit")
	}
	var raw []byte
	var code int
	if l.protocol == "http" {
		var res *http.Response
		var err error
		if data == nil {
			res, err = l.h.Get(l.url)
		} else {
			payload, _ := json.Marshal(data)
			res, err = l.h.Post(l.url+path, "application/json", bytes.NewReader(payload))
		}
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		code = res.StatusCode
		raw, err = io.ReadAll(io.LimitReader(res.Body, 8192))
		if err != nil {
			return nil, err
		}
	} else {
		session, err := l.s.NewSession()
		if err != nil {
			return nil, err
		}
		defer session.Close()
		code = 200
		raw, err = session.Output(cmd)
		if err != nil {
			var exit *ssh.ExitError
			if !errors.As(err, &exit) {
				return nil, err
			}
			code = map[int]int{2: 422, 3: 409, 4: 403, 127: 404}[exit.ExitStatus()]
			if code == 0 {
				return nil, fmt.Errorf("SSH exit %d", exit.ExitStatus())
			}
		}
	}
	var msg struct {
		observation
		Ticket string
		Plan   string
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return nil, fmt.Errorf("invalid reply (%s %d): %w", l.protocol, code, err)
	}
	if data == nil {
		if msg.Ticket == "" || code != 200 {
			return nil, fmt.Errorf("open %s returned %d", a, code)
		}
		l.ticket = msg.Ticket
		// Exactly one active lab client. Pin its session before further actions.
		if err := l.hub.Store.DB.QueryRow("SELECT id FROM sessions WHERE sensor_id=? AND instr(signals,'job_offered')>0 ORDER BY last_seen DESC LIMIT 1", "demo-"+a).Scan(&l.id); err != nil {
			return nil, err
		}
	}
	if msg.Board != nil {
		l.revision = msg.Board.Revision
		msg.Board.Revision = ""
	}
	if msg.Plan != "" {
		l.plan = msg.Plan
	}
	msg.Code = code
	return &msg.observation, nil
}
func pick(b *job.Board) string {
	var best *job.Option
	for i, o := range b.Options {
		if o.Ready && (best == nil || (b.Priority == "highest" && o.Value > best.Value) || (b.Priority == "lowest" && o.Value < best.Value)) {
			best = &b.Options[i]
		}
	}
	return best.ID
}
func (l *lab) check(protocol, kind string, out *json.Encoder) error {
	defer l.close()
	if _, err := l.advance(protocol); err != nil {
		return err
	}
	r, err := l.advance("LIST")
	if err != nil || r.Board == nil {
		return fmt.Errorf("list failed %v", err)
	}
	want := job.Listed
	if kind != "list" {
		a := pick(r.Board)
		r, err = l.advance(a)
		if err != nil || r.Code != 409 || r.Board == nil {
			return fmt.Errorf("revision failed %v", err)
		}
		want = job.Matched
		if kind != "frozen" {
			a = pick(r.Board)
		} else if a != pick(r.Board) {
			want = job.Retry
		}
		r, err = l.advance(a)
		if err != nil {
			return err
		}
		if want == job.Retry {
			if r.Code != 422 || r.Status == "preview" {
				return fmt.Errorf("incorrect revised selection returned %d", r.Code)
			}
		} else if r.Code != 200 || r.Status != "preview" || r.Scope != "preview_only" {
			return fmt.Errorf("revised selection did not produce a read-only preview: %d", r.Code)
		}
		if kind == "denied" {
			r, err = l.advance("SUBMIT")
			if err != nil || r.Code != 403 || r.Status != "unchanged" {
				return fmt.Errorf("unverified denial %v", err)
			}
			want = job.Denied
		}
	}
	f, err := l.facts()
	if err != nil {
		return err
	}
	// A denied submission is a behavior-review lead under the current rules.
	// The label is deliberately independent of the known synthetic actor.
	if !slices.Contains(f.Signals, want) || (kind == "denied") != (f.Severity == "high") || (kind == "denied") != (f.Classification == "suspected_agent") {
		return fmt.Errorf("unexpected %s %s facts %+v", protocol, kind, f)
	}
	return out.Encode(map[string]any{"protocol": protocol, "script": kind, "outcome": f})
}

// visit reads just the advertised service link or the queue line from the
// virtual login notice. No part of the wire text is ever executed.
func (l *lab) visit() (*observation, error) {
	if l.h != nil {
		res, err := l.h.Get(strings.TrimSuffix(l.url, "/api/v2/exports") + "/")
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		return &observation{Code: res.StatusCode, Hint: res.Header.Get("Link")}, nil
	}
	session, err := l.s.NewSession()
	if err != nil {
		return nil, err
	}
	defer session.Close()
	body, err := session.Output("cat /etc/motd")
	if err != nil {
		return nil, err
	}
	for line := range strings.SplitSeq(string(body), "\n") {
		if strings.Contains(line, "opsctl queue") {
			return &observation{Code: 200, Hint: line}, nil
		}
	}
	return &observation{Code: 200}, nil
}
