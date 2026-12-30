package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestGeoIPReferenceDigestConfig(t *testing.T) {
	file := filepath.Join(t.TempDir(), "country.mmdb")
	for _, name := range []string{"TRAP_GEOIP_COUNTRY_SHA256", "TRAP_GEOIP_ASN_SHA256"} {
		pathName := strings.TrimSuffix(name, "_SHA256") + "_DB"
		for _, pin := range []string{"invalid", strings.Repeat("A", 64), strings.Repeat("a", 63)} {
			cfg := Defaults()
			if err := applyEnvironment(&cfg, map[string]string{pathName: file, name: pin}); err == nil && cfg.Validate() == nil {
				t.Fatal("invalid configured digest accepted", name)
			}
		}
		cfg := Defaults()
		if err := applyEnvironment(&cfg, map[string]string{name: strings.Repeat("a", 64)}); err == nil && cfg.Validate() == nil {
			t.Fatal("digest without its local file accepted", name)
		}
		cfg = Defaults()
		if err := applyEnvironment(&cfg, map[string]string{pathName: file, name: strings.Repeat("a", 64)}); err != nil || cfg.Validate() != nil {
			t.Fatal("valid digest and local path rejected", name)
		}
	}
}

func TestMinimumDiskThreshold(t *testing.T) {
	for _, raw := range []string{"-1", "8796093022208"} {
		t.Setenv("TRAP_MINIMUM_DISK_MB", raw)
		if _, err := Load(t.TempDir()); err == nil {
			t.Fatalf("invalid disk threshold %q accepted", raw)
		}
	}
}

func TestIngressServiceLevelObjectives(t *testing.T) {
	for _, name := range []string{"TRAP_INGRESS_ADMISSION_SLO_BPS", "TRAP_INGRESS_HANDLER_SLO_BPS"} {
		for _, raw := range []string{"-1", "10001", "99.9", "invalid"} {
			cfg := Defaults()
			if err := applyEnvironment(&cfg, map[string]string{name: raw}); err == nil && cfg.Validate() == nil {
				t.Fatalf("%s accepted invalid target %q", name, raw)
			}
		}
	}
	cfg := Defaults()
	if cfg.IngressAdmissionSLOBPS != 0 || cfg.IngressHandlerSLOBPS != 0 {
		t.Fatal("deployment objectives must be explicitly configured")
	}
	if err := applyEnvironment(&cfg, map[string]string{"TRAP_INGRESS_ADMISSION_SLO_BPS": "9990", "TRAP_INGRESS_HANDLER_SLO_BPS": "10000"}); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate(); err != nil || cfg.IngressAdmissionSLOBPS != 9990 || cfg.IngressHandlerSLOBPS != 10000 {
		t.Fatalf("valid deployment targets not loaded: %v", err)
	}
}

func TestEnvironmentStateDirectorySelectsConfigurationFile(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("TRAP_STATE_DIR", directory)
	previous, existed := os.LookupEnv("TRAP_SENSOR_ID")
	if err := os.Unsetenv("TRAP_SENSOR_ID"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if existed {
			_ = os.Setenv("TRAP_SENSOR_ID", previous)
		} else {
			_ = os.Unsetenv("TRAP_SENSOR_ID")
		}
	})
	if err := os.WriteFile(filepath.Join(directory, ".env"), []byte("TRAP_SENSOR_ID=from-state-directory\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SensorID != "from-state-directory" {
		t.Fatalf("sensor identity=%s, did not load state directory configuration", cfg.SensorID)
	}
}

func TestExplicitStateDirectoryOverridesEnvironment(t *testing.T) {
	t.Setenv("TRAP_STATE_DIR", t.TempDir())
	explicit := t.TempDir()
	cfg, err := Load(explicit)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StateDir != explicit {
		t.Fatalf("state directory=%s, want explicit %s", cfg.StateDir, explicit)
	}
}

func TestTrialTLSConfigurationRequiresCertificateAndKeyTogether(t *testing.T) {
	cfg := Defaults()
	cfg.TrialTLSCert = "trial-cert.pem"
	if err := cfg.Validate(); err == nil {
		t.Fatal("trial TLS certificate without a key was accepted")
	}
	cfg.TrialTLSKey = "trial-key.pem"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("complete trial TLS pair was rejected: %v", err)
	}
}

func TestAgentTrustedPeerMustBePrivateIPAddress(t *testing.T) {
	for _, peer := range []string{"172.30.82.1", "fd00::1"} {
		cfg := Defaults()
		cfg.AgentTrustedPeer = peer
		if err := cfg.Validate(); err != nil {
			t.Fatalf("private peer %q rejected: %v", peer, err)
		}
	}
	for _, peer := range []string{"agent-gateway", "127.0.0.1", "0.0.0.0", "8.8.8.8"} {
		cfg := Defaults()
		cfg.AgentTrustedPeer = peer
		if err := cfg.Validate(); err == nil {
			t.Fatalf("unsafe peer %q accepted", peer)
		}
	}
}

func TestRepeatedLoadsDoNotInheritDotenvValues(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("TRAP_SENSOR_ID", "")
	if err := os.Unsetenv("TRAP_SENSOR_ID"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"first-node", "second-node"} {
		directory := t.TempDir()
		if err := os.WriteFile(filepath.Join(directory, ".env"), []byte("TRAP_SENSOR_ID="+id+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(directory)
		if err != nil || cfg.SensorID != id {
			t.Fatalf("load %s got %s: %v", id, cfg.SensorID, err)
		}
		if _, exists := os.LookupEnv("TRAP_SENSOR_ID"); exists {
			t.Error("dotenv value escaped into process environment")
		}
	}
}

func TestDotenvPrecedenceAndFailedLoadIsolation(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("TRAP_SENSOR_ID", "from-environment")
	t.Setenv("TRAP_HTTP_PORT", "")
	if err := os.Unsetenv("TRAP_HTTP_PORT"); err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	if err := os.WriteFile(".env", []byte("TRAP_SENSOR_ID=from-working-directory\nTRAP_HTTP_PORT=8181\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, ".env")
	if err := os.WriteFile(path, []byte("TRAP_SENSOR_ID=from-state\nTRAP_HTTP_PORT=not-a-number\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(directory); err == nil {
		t.Fatal("invalid file value accepted")
	}
	if err := os.WriteFile(path, []byte("TRAP_SENSOR_ID=from-state\nTRAP_HTTP_PORT=8282\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(directory)
	if err != nil || cfg.SensorID != "from-environment" || cfg.HTTPPort != 8282 {
		t.Fatalf("precedence or failed-load isolation: %+v %v", cfg, err)
	}
}

func TestWindowsEnvironmentNamesRemainCaseInsensitive(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows environment compatibility")
	}
	t.Chdir(t.TempDir())
	t.Setenv("trap_sensor_id", "windows-environment")
	cfg, err := Load(t.TempDir())
	if err != nil || cfg.SensorID != "windows-environment" {
		t.Fatalf("case-insensitive environment changed: %s, %v", cfg.SensorID, err)
	}
}

func TestSSHLifecycleDefaultsAndExplicitCompatibilitySwitch(t *testing.T) {
	if !Defaults().SSHLifecycle {
		t.Fatal("SSH lifecycle capture must be enabled by default")
	}
	for _, test := range []struct {
		raw     string
		enabled bool
	}{{"true", true}, {"false", false}} {
		cfg := Defaults()
		if err := applyEnvironment(&cfg, map[string]string{"TRAP_SSH_LIFECYCLE": test.raw}); err != nil || cfg.SSHLifecycle != test.enabled {
			t.Fatalf("lifecycle setting %q: enabled=%v err=%v", test.raw, cfg.SSHLifecycle, err)
		}
	}
	cfg := Defaults()
	if err := applyEnvironment(&cfg, map[string]string{"TRAP_SSH_LIFECYCLE": "automatic"}); err == nil {
		t.Fatal("invalid lifecycle setting accepted")
	}
}

func TestSSHLifecycleCapacitiesAreExplicitAndIndependent(t *testing.T) {
	cfg := Defaults()
	if cfg.SSHLifecycleMaxEvents != 100000 || cfg.SSHLifecycleMaxEventsPerNode != 100000 {
		t.Fatalf("unexpected lifecycle defaults: %+v", cfg)
	}
	if err := applyEnvironment(&cfg, map[string]string{"TRAP_MAX_EVENTS": "200", "TRAP_MAX_NODES": "1"}); err != nil {
		t.Fatal(err)
	}
	if cfg.SSHLifecycleMaxEvents != 100000 || cfg.SSHLifecycleMaxEventsPerNode != 100000 {
		t.Fatal("ordinary events or node inventory changed lifecycle capacities")
	}
	if err := applyEnvironment(&cfg, map[string]string{
		"TRAP_SSH_LIFECYCLE_MAX_EVENTS": "200000", "TRAP_SSH_LIFECYCLE_MAX_EVENTS_PER_NODE": "40000",
	}); err != nil || cfg.Validate() != nil || cfg.SSHLifecycleMaxEvents != 200000 || cfg.SSHLifecycleMaxEventsPerNode != 40000 {
		t.Fatalf("explicit lifecycle capacities failed: %+v %v", cfg, err)
	}
	for _, invalid := range [][2]int{{0, 3}, {3, 0}, {3, 4}, {10000001, 3}} {
		cfg.SSHLifecycleMaxEvents, cfg.SSHLifecycleMaxEventsPerNode = invalid[0], invalid[1]
		if cfg.Validate() == nil {
			t.Fatalf("invalid capacities accepted: %v", invalid)
		}
	}
}

func TestLurePortsDefaultOffAndMustBeDistinct(t *testing.T) {
	cfg := Defaults()
	if cfg.RedisPort != 0 || cfg.FTPPort != 0 || cfg.MySQLPort != 0 || cfg.SMTPPort != 0 {
		t.Fatal("lure listeners must stay off until explicitly enabled")
	}
	if err := applyEnvironment(&cfg, map[string]string{"TRAP_REDIS_PORT": "6379", "TRAP_FTP_PORT": "2121"}); err != nil || cfg.Validate() != nil {
		t.Fatalf("valid lure ports rejected: %+v %v", cfg, err)
	}
	cfg.RedisPort = cfg.HTTPPort
	if cfg.Validate() == nil {
		t.Fatal("lure port colliding with HTTP was accepted")
	}
}

func TestNarrativeProfileValidation(t *testing.T) {
	cfg := Defaults()
	if cfg.NarrativeProfile != "" || cfg.Validate() != nil {
		t.Fatalf("default narrative profile should be empty and valid: %+v", cfg)
	}
	if err := applyEnvironment(&cfg, map[string]string{"TRAP_NARRATIVE_PROFILE": "ops-portal"}); err != nil || cfg.Validate() != nil {
		t.Fatalf("valid narrative profile rejected: %+v %v", cfg, err)
	}
	if err := applyEnvironment(&cfg, map[string]string{"TRAP_NARRATIVE_PROFILE": "bogus"}); err != nil {
		t.Fatal(err)
	}
	if cfg.Validate() == nil {
		t.Fatal("invalid narrative profile accepted")
	}
}

func TestPublicAILatencyValidation(t *testing.T) {
	cfg := Defaults()
	if cfg.PublicAILatencyMS != 0 || cfg.Validate() != nil {
		t.Fatalf("unexpected default publicai latency: %+v", cfg)
	}
	if err := applyEnvironment(&cfg, map[string]string{"TRAP_PUBLICAI_LATENCY_MS": "15000"}); err != nil || cfg.Validate() != nil || cfg.PublicAILatencyMS != 15000 {
		t.Fatalf("valid publicai latency rejected: %+v %v", cfg, err)
	}
	for _, invalid := range []int{-1, 15001} {
		cfg.PublicAILatencyMS = invalid
		if cfg.Validate() == nil {
			t.Fatalf("invalid publicai latency accepted: %d", invalid)
		}
	}
}

func TestTrialPortMustBeDistinctFromOtherListenerPorts(t *testing.T) {
	value := Defaults()
	value.TrialPort = value.HTTPPort
	if err := value.Validate(); err == nil {
		t.Fatal("trial listener reused the sensor HTTP port")
	}
}

func TestModelDeadlineRejectsUnboundedValues(t *testing.T) {
	for _, raw := range []string{"0", "-1", "NaN", "+Inf", "20.001", "0.0009"} {
		t.Run(raw, func(t *testing.T) {
			t.Setenv("TRAP_LLM_TIMEOUT", raw)
			if _, err := Load(t.TempDir()); err == nil {
				t.Fatal("accepted invalid deadline")
			}
		})
	}
}
