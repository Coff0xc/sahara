package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

const observationPath = "/internal/v1/interact"

type collectorIdentity struct{ id, token, evidence, privacy, persona string }

type productionRig struct {
	options                                              productionOptions
	root, state, replica, certificate, key, address, url string
	admin, audit, privacy, sensorToken                   string
	client                                               *http.Client
	command                                              *exec.Cmd
	exit                                                 <-chan error
	identities                                           []collectorIdentity
	ledger                                               map[string]ledgerEntry
	sequence                                             int
}

type ledgerEntry struct {
	evidence    string
	fingerprint string
	confirmed   bool
}

func makeProductionRig(ctx context.Context, o productionOptions, root, replica string) (*productionRig, error) {
	// Avoid growing the receipt inventory during the measured baseline. Bound
	// the initial allocation for custom, high-rate exploration profiles.
	planned := int(o.Phase * time.Duration(2*o.SteadyEPS+o.BurstEPS) / time.Second)
	if !o.LoadOnly {
		planned += o.Backlog + 16
	}
	r := &productionRig{options: o, root: root, state: filepath.Join(root, "primary"), replica: filepath.Join(replica, "control.db"),
		certificate: filepath.Join(root, "fixture.pem"), key: filepath.Join(root, "fixture-key.pem"),
		admin: fixtureSecret(), audit: fixtureSecret(), privacy: fixtureSecret(), sensorToken: fixtureSecret(), ledger: make(map[string]ledgerEntry, min(planned, 100000))}
	address, err := reserveLoopback()
	if err != nil {
		return nil, err
	}
	r.address, r.url = address, "https://"+address
	pool, err := writeLoopbackTLS(r.certificate, r.key)
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		MaxIdleConns: o.Workers + 8, MaxIdleConnsPerHost: o.Workers + 8, ForceAttemptHTTP2: true}
	r.client = &http.Client{Transport: transport, Timeout: 20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	s, err := store.Open(ctx, filepath.Join(r.state, "control.db"), r.audit)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	registry, err := nodes.New(s, 2)
	if err != nil {
		return nil, err
	}
	for _, id := range []string{"capacity-a", "capacity-b"} {
		registered, err := registry.Create(ctx, nodes.CreateInput{ID: id, Label: "Synthetic protected capacity", ControlURL: r.url})
		if err != nil {
			return nil, err
		}
		deployment, ok := registered["deployment_env"].(string)
		if !ok {
			return nil, errors.New("registration did not issue credentials")
		}
		env := map[string]string{}
		for _, line := range strings.Split(deployment, "\n") {
			k, v, _ := strings.Cut(line, "=")
			env[k] = v
		}
		identity := collectorIdentity{id, env["TRAP_SENSOR_TOKEN"], env["TRAP_EVIDENCE_KEY"], env["TRAP_PRIVACY_KEY"], env["TRAP_PERSONA_SEED"]}
		if identity.token == "" || identity.evidence == "" || identity.privacy == "" || identity.persona == "" {
			return nil, errors.New("incomplete collector enrollment")
		}
		r.identities = append(r.identities, identity)
	}
	if err = r.seed(ctx, s); err != nil {
		return nil, err
	}
	return r, nil
}

func fixtureSecret() string { return rand.Text() + rand.Text() }

func writeLoopbackTLS(certificate, key string) (*x509.CertPool, error) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Minute), NotAfter: now.Add(24 * time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	encoded, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	if err != nil {
		return nil, err
	}
	privateBytes, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		return nil, err
	}
	if err = os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateBytes}), 0600); err != nil {
		return nil, err
	}
	publicPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: encoded})
	if err = os.WriteFile(certificate, publicPEM, 0600); err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(publicPEM) {
		return nil, errors.New("could not load loopback TLS certificate")
	}
	return pool, nil
}

// Seed through SQLite in one offline import, with genuine event IDs and
// evidence. Time spent creating the historical fixture is outside load phases.
func (r *productionRig) seed(ctx context.Context, s *store.Store) error {
	const fixture = `WITH RECURSIVE fixture(i,transport,node) AS (
   SELECT 1,'ssh','capacity-b'
   UNION ALL SELECT i+1,CASE (i+1)%10 WHEN 7 THEN 'ssh' WHEN 8 THEN 'ssh' WHEN 9 THEN 'redis' ELSE 'http' END,
   CASE (i+1)%2 WHEN 0 THEN 'capacity-a' ELSE 'capacity-b' END FROM fixture WHERE i<?1
 ) `
	return s.Write(ctx, func(tx *sql.Tx) error {
		anchor := time.Now().Unix()
		if _, err := tx.ExecContext(ctx, fixture+`
      INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
      SELECT printf('10000000-0000-4000-8000-%012x',i),node||'-'||CASE WHEN transport='redis' THEN 'http' ELSE transport END,printf('%064x',i),'0123456789abcdef01234567',transport,
      ?2-i%172800,?2-i%172800,1,'observed',0,'unknown','[]','','','[]' FROM fixture`, r.options.Sessions, anchor); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, fixture+`
      INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
      SELECT printf('00000000-0000-4000-8000-%012x',i),printf('10000000-0000-4000-8000-%012x',i),1,?2-i%172800,
      'root',CASE transport WHEN 'ssh' THEN 'SSH' WHEN 'redis' THEN 'OTHER' ELSE 'GET' END,
      CASE WHEN i%50=0 THEN '["workflow_entry_display"]' ELSE '[]' END,'observed',0,
      '{"status":200,"body":"Synthetic baseline","media_type":"text/plain","source":"rules"}' FROM fixture;
      INSERT INTO requests SELECT id,printf('%064d',ROWID) FROM events`, r.options.Sessions, anchor); err != nil {
			return err
		}
		insert, err := tx.PrepareContext(ctx, "INSERT INTO event_evidence(event_id,node_id,sealed,source_ref) VALUES(?,?,?,?)")
		if err != nil {
			return err
		}
		defer insert.Close()
		for i := 1; i <= r.options.Sessions; i++ {
			transport := "http"
			switch i % 10 {
			case 7, 8:
				transport = "ssh"
			case 9:
				transport = "redis"
			}
			if i == 1 {
				transport = "ssh"
			}
			identity := r.identities[i%2]
			id := uuid.MustParse(fmt.Sprintf("00000000-0000-4000-8000-%012x", i))
			sealed, err := evidence.Capture(identity.evidence, "192.0.2.16", transport, "synthetic retained status observation", "fixture", id, sensorID(identity, transport), nil)
			if err != nil {
				return err
			}
			if _, err = insert.ExecContext(ctx, id.String(), identity.id, sealed, strings.Repeat("a", 32)); err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *productionRig) environment(restore bool) []string {
	var env []string
	for _, variable := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(variable), "TRAP_") {
			env = append(env, variable)
		}
	}
	env = append(env, "TRAP_ADMIN_TOKEN="+r.admin, "TRAP_SENSOR_TOKEN="+r.sensorToken, "TRAP_AUDIT_KEY="+r.audit,
		"TRAP_PRIVACY_KEY="+r.privacy, "TRAP_CONTROL_TLS_CERT="+r.certificate, "TRAP_CONTROL_TLS_KEY="+r.key,
		"TRAP_MAX_EVENTS=10000000", "TRAP_REQUESTS_PER_MINUTE=10000")
	if !restore {
		env = append(env, "TRAP_RECOVERY_REPLICA="+r.replica)
	}
	return env
}

func (r *productionRig) start(ctx context.Context) error {
	_, port, err := net.SplitHostPort(r.address)
	if err != nil {
		return err
	}
	r.command = exec.CommandContext(ctx, r.options.Binary, "serve", "control", "--host", "127.0.0.1", "--port", port, "--state-dir", r.state)
	r.command.Env = r.environment(false)
	r.command.Dir = r.root
	if err = r.command.Start(); err != nil {
		return err
	}
	exit := make(chan error, 1)
	command := r.command
	go func() { exit <- command.Wait(); close(exit) }()
	r.exit = exit
	ready, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if status, _, _, err := r.request(ready, http.MethodGet, "/readyz", "", nil); err == nil && status == 200 {
			return nil
		}
		select {
		case err := <-exit:
			return fmt.Errorf("fixture controller exited during startup: %v", err)
		case <-ready.Done():
			return fmt.Errorf("fixture controller readiness: %w", ready.Err())
		case <-ticker.C:
		}
	}
}

func (r *productionRig) stop() error {
	if r.exit == nil {
		return nil
	}
	killErr := r.command.Process.Kill()
	<-r.exit
	r.command, r.exit = nil, nil
	r.client.CloseIdleConnections()
	if errors.Is(killErr, os.ErrProcessDone) {
		return nil
	}
	return killErr
}

func (r *productionRig) close() { _ = r.stop(); r.client.CloseIdleConnections() }

func (r *productionRig) request(ctx context.Context, method, path, token string, input []byte) (int, http.Header, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, r.url+path, bytes.NewReader(input))
	if err != nil {
		return 0, nil, nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := r.client.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	return res.StatusCode, res.Header, data, err
}

func sensorID(identity collectorIdentity, transport string) string {
	if model.LureTransport(transport) {
		return identity.id + "-http"
	}
	return identity.id + "-" + transport
}

func (r *productionRig) loadObservation(i int, identity collectorIdentity, transport string) (model.Observation, error) {
	o := observation(i)
	o.EventID = uuid.NewSHA1(uuid.NameSpaceOID, []byte("sahara-p2/live/"+strconv.Itoa(i)))
	o.SensorID, o.Transport = sensorID(identity, transport), transport
	o.SessionKey = fmt.Sprintf("%064x", 200000000+i/3)
	o.Respond = true
	if transport == "ssh" {
		o.Method = "SSH"
	}
	if model.LureTransport(transport) {
		o.Target, o.Method, o.Respond = "login", "OTHER", false
	}
	var err error
	o.Evidence, err = evidence.Capture(identity.evidence, "192.0.2.8", transport, "synthetic status and artifact inventory", strings.Repeat("reference ", 40+i%20), o.EventID, o.SensorID, nil)
	if err != nil {
		return o, err
	}
	return o, o.Validate()
}

func (r *productionRig) send(ctx context.Context, o model.Observation, identity collectorIdentity) (int, string, error) {
	raw, err := json.Marshal(o)
	if err != nil {
		return 0, "", err
	}
	status, header, response, err := r.request(ctx, http.MethodPost, observationPath, identity.token, raw)
	if err != nil || status != http.StatusOK {
		return status, header.Get("Retry-After"), err
	}
	var reply model.Reply
	if err = json.Unmarshal(response, &reply); err != nil {
		return status, "", errors.New("invalid ingestion acknowledgement")
	}
	if err = reply.Validate(); err != nil {
		return status, "", err
	}
	if reply.SessionID == "" {
		return status, "", errors.New("acknowledged observation has no session")
	}
	return status, "", nil
}
