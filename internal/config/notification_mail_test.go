package config

import (
	"path/filepath"
	"testing"
)

func TestNotificationMailConfigurationScope(t *testing.T) {
	cfg := Defaults()
	if cfg.NotificationMailFile != "" {
		t.Fatal("mail not disabled by default")
	}
	path := filepath.Join(t.TempDir(), "fixture.mail.json")
	if err := applyEnvironment(&cfg, map[string]string{"TRAP_NOTIFICATION_MAIL_FILE": path}); err != nil || cfg.NotificationMailFile != path || cfg.Validate() != nil {
		t.Fatal("invalid relay path parser", err)
	}
	for _, role := range []string{"sensor", "terminal", "agent"} {
		if cfg.RequireSecrets(role) == nil {
			t.Fatal("mail allowed outside control", role)
		}
	}
	for _, bad := range []string{"relative.mail.json", path + ".txt", path + ":stream.mail.json", `\\remote.invalid\share\relay.mail.json`} {
		cfg.NotificationMailFile = bad
		if cfg.Validate() == nil {
			t.Fatal("unsafe relay path accepted")
		}
	}
}

func TestNotificationHandoffConfigurationScope(t *testing.T) {
	cfg := Defaults()
	if cfg.NotificationHandoffFile != "" {
		t.Fatal("handoff enabled by default")
	}
	path := filepath.Join(t.TempDir(), "fixture.handoff.json")
	if err := applyEnvironment(&cfg, map[string]string{"TRAP_NOTIFICATION_HANDOFF_FILE": path}); err != nil || cfg.NotificationHandoffFile != path || cfg.Validate() != nil {
		t.Fatal("invalid handoff path parser", err)
	}
	for _, role := range []string{"sensor", "terminal", "agent"} {
		if cfg.RequireSecrets(role) == nil {
			t.Fatal("handoff allowed outside control", role)
		}
	}
	for _, bad := range []string{"relative.handoff.json", path + ".txt", path + ":stream.handoff.json", `\\remote.invalid\share\relay.handoff.json`} {
		cfg.NotificationHandoffFile = bad
		if cfg.Validate() == nil {
			t.Fatal("unsafe handoff path accepted")
		}
	}
}
