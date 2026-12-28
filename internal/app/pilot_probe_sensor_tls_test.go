package app

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/pilot"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

func checkPilotHTTPSOnline(t *testing.T, ctx context.Context, root string) {
	t.Helper()
	spec := pilot.Spec{Topology: "single", Site: strings.Repeat("b", 32), Nodes: 1}
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal("cannot create ephemeral pilot fixture")
	}
	source, err := (pilotOptions{site: root}).source(ctx, spec, key)
	if err != nil {
		t.Fatal("cannot bind running sensor HTTPS fixture")
	}
	sample := source.probe(ctx, pilot.Plan{Spec: spec, Profile: source.profile}, key)
	if sample.State() != "ready" || sample.Reason != "ok" || len(sample.Devices) != 1 || sample.Devices[0].HTTP.Recovery == nil {
		t.Fatal("pilot could not observe managed HTTPS health")
	}
	data, err := json.Marshal(sample)
	if err != nil {
		t.Fatal("cannot read synthetic sample")
	}
	supportNoHTTPSSecrets(t, root, string(data))
}

func TestPilotSensorTLSBinding(t *testing.T) {
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal("ephemeral signing key unavailable")
	}
	s := pilot.Spec{Topology: "personal", Site: strings.Repeat("e", 32), Nodes: 1}
	// Existing managed plans must continue to match without any new fields
	// when the sensor uses HTTP, including sites with a TLS control center.
	plain, _ := backupTestSite(t)
	runtimeTLSFixture(t, plain)
	legacy, err := (pilotOptions{site: plain}).source(t.Context(), s, key)
	if err != nil {
		t.Fatal("cannot read pre-HTTPS fixture")
	}
	fields := append([]string{legacy.root}, localRoles[:]...)
	for _, file := range []string{"site.json", "sensor/.env", "terminal/.env", "control/.env", "sensor/cert.pem"} {
		fields = append(fields, pilot.Digest(updateRead(t, filepath.Join(legacy.root, file))))
	}
	if legacy.profile != pilotBinding(key, s.Site, "managed", fields...) {
		t.Fatal("plain sensor changed legacy pilot binding")
	}
	plainConfig := filepath.Join(plain, "sensor", ".env")
	plainBytes := updateRead(t, plainConfig)
	if os.WriteFile(plainConfig, append(append([]byte{}, plainBytes...), '\n'), 0600) != nil {
		t.Fatal("cannot vary synthetic plain HTTP configuration")
	}
	if stale := legacy.probe(t.Context(), pilot.Plan{Spec: s, Profile: legacy.profile}, key); stale.Reason != "configuration" || stale.Free != nil || len(stale.Devices) != 0 {
		t.Fatal("plain sensor observed a changed frozen profile")
	}
	if os.WriteFile(plainConfig, plainBytes, 0600) != nil {
		t.Fatal("cannot restore synthetic plain HTTP configuration")
	}

	root, _ := supportHTTPSFixture(t)
	options := pilotOptions{site: root}
	first, err := options.source(t.Context(), s, key)
	if err != nil {
		t.Fatal("cannot bind HTTPS sensor")
	}
	read := func(wantSame bool) {
		t.Helper()
		fresh, err := options.source(t.Context(), s, key)
		if err != nil || fresh.profile == "" || (fresh.profile == first.profile) != wantSame {
			t.Fatal("unexpected pilot binding for sensor certificate material")
		}
	}
	read(true)
	for _, name := range []string{first.node.SensorTLSCert, first.node.SensorTLSKey, first.node.SensorTLSCA} {
		raw := updateRead(t, name)
		// Still the same valid certificate or key. Even a byte-only
		// re-encoding at the same file name changes the frozen evidence.
		if os.WriteFile(name, append(append([]byte{}, raw...), '\n'), 0600) != nil {
			t.Fatal("cannot vary synthetic material")
		}
		read(false)
		if os.WriteFile(name, raw, 0600) != nil {
			t.Fatal("cannot restore synthetic material")
		}
		read(true)
	}
	leaf, ca, server, err := newLoopbackSensorPair()
	if err != nil {
		t.Fatal("cannot renew synthetic certificate")
	}
	for name, data := range map[string][]byte{first.node.SensorTLSCert: leaf, first.node.SensorTLSKey: server, first.node.SensorTLSCA: ca} {
		if os.WriteFile(name, data, 0600) != nil {
			t.Fatal("cannot install synthetic replacement")
		}
	}
	read(false)
	if stale := first.probe(t.Context(), pilot.Plan{Spec: s, Profile: first.profile}, key); stale.State() != "unknown" || stale.Reason != "configuration" || stale.Free != nil || len(stale.Devices) != 0 {
		t.Fatal("mixed pre- and post-renewal state")
	}
	if os.WriteFile(first.node.SensorTLSCA, []byte("hidden-marker"), 0600) != nil {
		t.Fatal("cannot set malformed fixture root")
	}
	if bad, err := options.source(t.Context(), s, key); !errors.Is(err, errPilotSource) || bad.profile != "" || strings.Contains(err.Error(), root) {
		t.Fatal("invalid sensor trust root was accepted or its path exposed")
	}
}

func TestPilotSensorTLSRotationLedger(t *testing.T) {
	root, site := supportHTTPSFixture(t)
	cfg, err := site.roleConfig(root, "sensor")
	if err != nil {
		t.Fatal("cannot read synthetic sensor configuration")
	}
	dir := testPrivateParent(t)
	opts := pilotOptions{site: root, ledger: filepath.Join(dir, "ledger"), receipts: filepath.Join(testPrivateParent(t), "receipts")}
	if err := privatefile.Mkdir(opts.receipts); err != nil {
		t.Fatal("cannot create separate receipt fixture")
	}
	priv := filepath.Join(dir, "observer.pilot.key")
	review := filepath.Join(dir, "reviewer.pilot.key")
	reviewTrust := filepath.Join(dir, "reviewer.pilot.pub")
	pilotRun(t, true, "keygen", "--signing-key", priv, "--trust", filepath.Join(dir, "observer.pilot.pub"))
	var trust struct {
		Digest string `json:"trust_sha256"`
	}
	if json.Unmarshal(pilotRun(t, true, "keygen", "--signing-key", review, "--trust", reviewTrust), &trust) != nil || trust.Digest == "" {
		t.Fatal("cannot create independent synthetic witness")
	}
	self, err := os.Executable()
	var check restartPolicy
	if err != nil || check.verifyProgram(t.Context(), self) != nil {
		t.Fatal("cannot bind synthetic candidate")
	}
	// Keep the synthetic observation away from the UTC day/slot boundary.
	// The pilot policy still uses the real clock.
	if wait := time.Until(time.Now().Truncate(15 * time.Minute).Add(15 * time.Minute)); wait < 5*time.Second {
		time.Sleep(wait + 10*time.Millisecond)
	}
	s := pilot.Spec{Site: strings.Repeat("b", 32), Format: pilot.SpecFormat, Scope: "synthetic", Topology: "single",
		Start: time.Now().Unix() / pilot.DaySeconds * pilot.DaySeconds, Step: 900, Nodes: 1, Candidate: check.programHash,
		Maintenance: []pilot.Maintenance{}, Configuration: pilot.Digest([]byte("synthetic deployment")), Authorization: pilot.Digest([]byte("synthetic test"))}
	spec, err := json.Marshal(s)
	path := filepath.Join(dir, "input.pilot.json")
	if err != nil || privatefile.WriteExclusive(path, spec) != nil {
		t.Fatal("cannot write synthetic plan")
	}
	var plan struct {
		Digest string `json:"plan_sha256"`
	}
	result := pilotRun(t, true, "plan", "--site", root, "--spec", path, "--ledger", opts.ledger, "--signing-key", priv, "--review-trust", reviewTrust, "--review-sha256", trust.Digest)
	if json.Unmarshal(result, &plan) != nil || len(plan.Digest) != 64 {
		t.Fatal("cannot create pilot plan")
	}
	common := []string{"--ledger", opts.ledger, "--receipts", opts.receipts, "--plan-sha256", plan.Digest}
	pilotRun(t, true, append([]string{"witness", "--day", "0", "--signing-key", review}, common...)...)
	originalDigests := []string{}
	leaf, ca, secret, err := newLoopbackSensorPair()
	if err != nil {
		t.Fatal("cannot generate fresh loopback material")
	}
	for file, body := range map[string][]byte{cfg.SensorTLSCert: leaf, cfg.SensorTLSKey: secret, cfg.SensorTLSCA: ca} {
		originalDigests = append(originalDigests, pilot.Digest(updateRead(t, file)), pilot.Digest(body))
		if os.WriteFile(file, body, 0600) != nil {
			t.Fatal("cannot install synthetic replacement")
		}
	}
	// The replacement is valid for this same endpoint. A plan tied to the
	// prior private material still cannot use it as a matching observation.
	if _, err := siteSensorCertificate(cfg, time.Now()); err != nil {
		t.Fatal("replacement fixture is not valid")
	}
	out := pilotRun(t, true, append([]string{"sample", "--site", root, "--signing-key", priv}, common...)...)
	var summary struct{ Status, Diagnostic, Control string }
	if json.Unmarshal(out, &summary) != nil || summary.Status != "unknown" || summary.Control != "unknown" || summary.Diagnostic != "configuration" {
		t.Fatal("did not mark renewal as a configuration change")
	}
	record := updateRead(t, opts.dayFile(1))
	signed := updateRead(t, filepath.Join(opts.ledger, pilotPlanFile))
	p, err := pilot.Open(signed, plan.Digest)
	if err != nil {
		t.Fatal("cannot authenticate synthetic plan")
	}
	day, err := pilot.ReadDay(p, plan.Digest, 1, record)
	if err != nil || len(day.Records) != 1 || day.Records[0].Probe.Reason != "configuration" || day.Records[0].Probe.Free != nil || len(day.Records[0].Probe.Devices) != 0 {
		t.Fatal("authenticated day did not preserve the configuration gap")
	}
	combined := string(record) + string(signed) + string(out)
	supportNoHTTPSSecrets(t, root, combined)
	for _, digest := range originalDigests {
		if strings.Contains(combined, digest) {
			t.Fatal("pilot ledger disclosed a reusable credential digest")
		}
	}
}
