package model

import (
	"slices"
	"testing"

	"github.com/Coff0xc/sahara/internal/job"
)

func TestTechniqueMetadataContract(t *testing.T) {
	types := map[string]bool{}
	for n, test := range []struct {
		transport, method, target string
		signals, want             []string
	}{
		{"http", "GET", "config", []string{"sensitive_path", "scanner", "scanner"}, []string{"T1595", "T1552.001"}},
		{"http", "POST", "unknown", []string{"sql_probe", "shell_probe"}, []string{"T1190", "T1059.004"}},
		{"http", "HEAD", "login", []string{"sensitive_path"}, nil},
		{"http", "POST", "login", []string{"planted_credential"}, []string{"T1078"}},
		{"http", "GET", "debug", []string{"sensitive_path"}, nil},
		{"http", "GET", "config", nil, nil},
		{"http", "GET", "config", []string{"sensitiveXpatH", "sensitive_xpath", "planted_credential"}, nil},
		{"http", "GET", job.Receipt, []string{"sql_probe", "shell_probe", "scanner"}, nil},
		{"mysql", "GET", "config", []string{"sql_probe", "sensitive_path"}, nil},
		{"ssh", "SSH", "cat_passwd", nil, []string{"T1087.001"}},
		{"ssh", "SSH", "cat_config", []string{"sensitive_path"}, []string{"T1552.001"}},
		{"ssh", "SSH", "whoami", nil, []string{"T1033"}},
		{"ssh", "SSH", "id", nil, []string{"T1033"}},
		{"ssh", "SSH", "uname", nil, []string{"T1082"}},
		{"ssh", "SSH", "ls", nil, []string{"T1083"}},
		{"ssh", "GET", "ls", nil, nil},
		{"ssh", "SSH", "ssh_login", []string{"unattributed_login", "unknown_key"}, nil},
		{"ssh", "SSH", "ssh_login", []string{"planted_credential"}, []string{"T1078"}},
		{"http", "GET", "ls", nil, nil},
		{"ssh", "SSH", "unknown", []string{"agent_trace", "instruction_override"}, nil},
	} {
		ids := EventTechniques(test.transport, test.method, test.target, test.signals)
		if !slices.Equal(ids, test.want) {
			t.Fatalf("row %d: %v", n, ids)
		}
		for _, id := range ids {
			types[id] = true
		}
	}
	snapshot := Techniques()
	if len(snapshot) != 9 || len(types) != len(snapshot) {
		t.Fatal("uncovered techniques")
	}
	for _, item := range snapshot {
		if !types[item.ID] || !KnownTactic(item.Tactic) || item.Label == "" || item.TacticLabel == "" || item.Basis == "" || item.Evidence == "" || item.Alternative == "" || item.Review == "" {
			t.Fatal("incomplete catalog")
		}
	}
	snapshot[0].Label = "modified"
	if r, ok := TechniqueByID(snapshot[0].ID); !ok || r.Label == "modified" {
		t.Fatal("catalog leaked writable memory")
	}
}
