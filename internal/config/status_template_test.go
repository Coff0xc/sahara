package config

import (
	"path/filepath"
	"testing"
)

func TestStatusAndTelnetConfiguration(t *testing.T) {
	c := Defaults()
	if c.TelnetPort != 0 || c.StatusPort != 0 || c.StatusTemplateFile != "" {
		t.Fatal("listeners not disabled")
	}
	if err := applyEnvironment(&c, map[string]string{"TRAP_TELNET_PORT": "10023"}); err != nil || c.TelnetPort != 10023 || c.Validate() != nil {
		t.Fatal("builtin Telnet", err)
	}
	path := filepath.Join(t.TempDir(), "synthetic.status.json")
	if err := applyEnvironment(&c, map[string]string{"TRAP_STATUS_PORT": "10024", "TRAP_STATUS_TEMPLATE_FILE": path}); err != nil || c.StatusTemplateFile != path || c.StatusPort != 10024 || c.Validate() != nil {
		t.Fatal("server profile", err)
	}
	for _, change := range []func(*Config){
		func(a *Config) { a.StatusPort = a.HTTPPort },
		func(a *Config) { a.TelnetPort = a.StatusPort },
		func(a *Config) { a.TelnetPort = -1 },
		func(a *Config) { a.StatusPort = 65536 },
		func(a *Config) { a.StatusTemplateFile = "" },
		func(a *Config) { a.StatusTemplateFile = "relative.status.json" },
		func(a *Config) { a.StatusTemplateFile = path + ".other" },
		func(a *Config) { a.StatusTemplateFile = `\\invalid.example\share\file.status.json` },
		func(a *Config) { a.StatusTemplateFile = path + ":extra.status.json" },
		func(a *Config) { a.StatusPort = 0; a.TelnetPort = 0 },
	} {
		bad := c
		change(&bad)
		if bad.Validate() == nil {
			t.Fatal("invalid configuration accepted")
		}
	}
}
