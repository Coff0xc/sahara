package terminal

import (
	"strings"
	"testing"
)

func TestSyntheticHelpContract(t *testing.T) {
	for _, linked := range []bool{false, true} {
		help := jobHelp(linked)
		for _, phrase := range []string{"read-only", "opsctl queue", "opsctl list TICKET", "opsctl preview REVISION CHOICE", "opsctl submit PLAN", "exit 4"} {
			if !strings.Contains(help, phrase) {
				t.Errorf("help is missing %q", phrase)
			}
		}
		if strings.Contains(help, "opsctl queue REFERENCE") != linked {
			t.Error("reference usage must follow the workflow setting")
		}
	}
	shell := fixtureShell(t)
	if help := shell.Execute(t.Context(), "help"); !strings.Contains(help.Stdout, "Synthetic terminal") {
		t.Fatal(help)
	}
	for _, input := range []string{"echo hello &", "echo 'unfinished", "echo safe |", "echo one &&", strings.Repeat("true;", 17)} {
		got := shell.Execute(t.Context(), input)
		if got.Status != 2 || !strings.HasPrefix(got.Stderr, "Synthetic terminal") || strings.Contains(got.Stderr, "bash: syntax error") {
			t.Errorf("%q: %+v", input, got)
		}
	}
}
