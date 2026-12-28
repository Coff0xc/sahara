package app

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestHelpTopics(t *testing.T) {
	var out bytes.Buffer
	call := func(args ...string) string {
		t.Helper()
		out.Reset()
		if err := Run(t.Context(), args, &out, io.Discard); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if call("help") != call("--help") || call("-h") != call("help") {
		t.Fatal("different legacy usage")
	}
	list := call("help", "--list")
	var index helpIndex
	if json.Unmarshal([]byte(call("help", "--json")), &index) != nil || index.Format != "sahara-command-index-v1" || len(index.Commands) != len(publicTopics) {
		t.Fatal("incomplete command index")
	}
	usage := helpSynopses()
	if len(index.Commands) == 0 || len(usage) != len(index.Commands) {
		t.Fatal("command synopsis drift")
	}
	for i, item := range index.Commands {
		if !reflect.DeepEqual(item.Usage, usage[item.Command]) || len(item.Usage) == 0 || !strings.Contains(list, item.ZH) || !strings.Contains(list, item.EN) ||
			!strings.HasPrefix(item.Manual, "docs/") || !strings.HasSuffix(item.Manual, ".md") || strings.Contains(item.Manual, "..") ||
			item.Command != publicTopics[i].Command || strings.HasPrefix(item.Command, "_") {
			t.Fatalf("missing help for %s", item.Command)
		}
		body := call("help", item.Command)
		if !strings.Contains(body, item.Manual) || !strings.Contains(body, item.ZH) || !strings.Contains(body, item.EN) {
			t.Fatal("missing localized reference")
		}
		for _, line := range item.Usage {
			if !strings.HasPrefix(line+" ", "sahara "+item.Command+" ") || !strings.Contains(body, line) {
				t.Fatal("incorrect synopsis")
			}
		}
		delete(usage, item.Command)
	}
	if len(usage) != 0 {
		t.Fatal("unlisted command")
	}
	for _, query := range []string{"备份", "BackUP", "backup", " 恢复 "} {
		var result helpIndex
		if json.Unmarshal([]byte(call("help", "--find", query, "--json")), &result) != nil ||
			!slices.ContainsFunc(result.Commands, func(row commandHelp) bool { return row.Command == "site-snapshot" }) {
			t.Fatal("expected backup reference")
		}
	}
	if strings.Contains(call("--help", "site-snapshot"), "sahara site-backups") {
		t.Fatal("ambiguous help")
	}
	for _, args := range [][]string{{"--find"}, {"--find", " "}, {"--find", "a\nb"}, {"--find", "--list"}, {"--json", "--json"},
		{"_site-role"}, {"other-nonexistent-private"}, {"--find", strings.Repeat("字", 65)}, {"version", "--find", "secret"}, {"--find", "unmatched-synthetic-topic"}} {
		out.Reset()
		err := Run(t.Context(), append([]string{"help"}, args...), &out, io.Discard)
		if err == nil || out.Len() != 0 || strings.Contains(err.Error(), "private") {
			t.Fatal("unknown topic output")
		}
	}
}

func TestHelpExecutable(t *testing.T) {
	cwd := siteSnapshotFolder(t)
	program := testSiteExecutable(t)
	for _, cmdline := range [][]string{{"help", "update", "--json"}, {"help", "--find", "行为"}, {"help", "--list"}} {
		cmd := exec.CommandContext(t.Context(), program, cmdline...)
		configureSiteCommand(cmd)
		cmd.Dir = cwd
		cmd.Env = append(os.Environ(), "TRAP_STATE_DIR="+filepath.Join(cwd, "absent"), "TRAP_AUDIT_KEY=synthetic-value")
		var out, diagnostic bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &diagnostic
		if cmd.Run() != nil || diagnostic.Len() != 0 || out.Len() == 0 || strings.Contains(out.String(), "synthetic-value") ||
			strings.Contains(out.String(), cwd) || strings.Contains(out.String(), "_site-role") {
			t.Fatal("offline help failed")
		}
		if cmdline[1] == "update" {
			var j helpIndex
			if json.Unmarshal(out.Bytes(), &j) != nil || len(j.Commands) != 1 || j.Commands[0].Command != "update" ||
				!strings.Contains(strings.Join(j.Commands[0].Usage, "\n"), "sahara update preflight ") {
				t.Fatal("missing update preview")
			}
		}
	}
	if entries, err := os.ReadDir(cwd); err != nil || len(entries) != 0 {
		t.Fatal("help populated a working directory")
	}
}
