package terminal

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/evidence"
	"golang.org/x/crypto/ssh"
)

func TestVirtualReadingAndDirectoryState(t *testing.T) {
	sh := fixtureShell(t)
	sh.Tree.Dirs["/tmp/books"] = true
	for name, text := range map[string]string{"one": "a 中\nbb\nend", "two": "next\n", "empty": "", "-file": "ok", ".dot": "hidden"} {
		if err := sh.Tree.Write("/tmp/books/"+name, text, sh.Username, false); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		cmd, out string
		status   int
	}{
		{"echo $PWD", "/root\n", 0},
		{"cd -", "", 1},
		{"cd -P -- /tmp/books; pwd -L", "/tmp/books\n", 0},
		{"cd /tmp /root", "", 1},
		{"cd -; echo $OLDPWD; cd -", "/root\n/tmp/books\n/tmp/books\n", 0},
		{"ls -1", "-file\nempty\none\ntwo\n", 0},
		{"ls -1A", "-file\n.dot\nempty\none\ntwo\n", 0},
		{"ls -d /tmp/books", "/tmp/books\n", 0},
		{"ls -- -file", "-file\n", 0},
		{"ls --invalid", "", 2},
		{"cat -- -file", "ok", 0},
		{"cat -n one two", "     1\ta 中\n     2\tbb\n     3\tendnext\n", 0},
		{"printf 'a\\n\\n\\nb' | cat -bs", "     1\ta\n\n     2\tb", 0},
		{"printf data | cat - -", "data", 0},
		{"head -n0 one", "", 0},
		{"head -n -1 one", "a 中\nbb\n", 0},
		{"head -2 one", "a 中\nbb\n", 0},
		{"head -n1 one two", "==> one <==\na 中\n\n==> two <==\nnext\n", 0},
		{"head -q --lines=1 one two", "a 中\nnext\n", 0},
		{"tail --lines +2 one", "bb\nend", 0},
		{"tail -n1 one", "end", 0},
		{"tail -n0 two", "", 0},
		{"tail empty", "", 0},
		{"head empty", "", 0},
		{"wc -lwmc one", "2 4 10 12 one\n", 0},
		{"wc -l two one", "1 two\n2 one\n3 total\n", 0},
		{"wc -l < one", "2\n", 0},
		{"printf 文 | wc -mc", "1 3\n", 0},
		{"wc -- -file", "0 1 2 -file\n", 0},
		{"head -n", "", 1},
		{"tail -n invalid one", "", 1},
		{"wc /missing", "", 1},
		{"cat .", "", 1},
		{"cat -z one", "", 1},
		{"help cat", "cat [-nbs] [--] [file ...]\n", 0},
		{"tail --help", "tail [-q] [-n N] [--] [file ...]\n", 0},
		{"help missing", "", 1},
	} {
		got := sh.Execute(t.Context(), tc.cmd)
		if got.Status != tc.status || sh.Status != got.Status || got.Stdout != tc.out || (got.Stderr != "") != (tc.status != 0) {
			t.Errorf("%q: got %+v and shell status %d, want %q / %d", tc.cmd, got, sh.Status, tc.out, tc.status)
		}
	}
}

func TestVirtualFileOutputLimitsRemainIndependent(t *testing.T) {
	sh := fixtureShell(t)
	data := strings.Repeat("中", FileBytes/3)
	if err := sh.Tree.Write("/tmp/page", data, sh.Username, false); err != nil {
		t.Fatal(err)
	}
	if got := sh.Execute(t.Context(), "cat /tmp/page"); !got.Truncated || len(got.Stdout)+len(got.Stderr) > OutputBytes || !utf8.ValidString(got.Stdout) {
		t.Fatalf("terminal bound: %+v", got)
	}
	if got := sh.Execute(t.Context(), "cat /tmp/page > /tmp/copy"); got.Status != 0 || sh.Tree.Files["/tmp/copy"] != data {
		t.Fatal("terminal limit incorrectly truncated a virtual file")
	}
	if got := sh.Execute(t.Context(), "cat /tmp/page /tmp/page > /tmp/copy"); got.Status != 1 || sh.Tree.Files["/tmp/copy"] != data {
		t.Fatal("oversized virtual write changed the file")
	}
	if got := sh.Execute(t.Context(), "wc "+strings.Repeat("/tmp/page ", 10)); got.Status != 1 || !strings.Contains(got.Stderr, "quota") {
		t.Fatal("input aggregate limit not enforced")
	}
}

func TestShellExitAndLastStatus(t *testing.T) {
	for _, tc := range []struct {
		cmd    string
		status int
		close  bool
	}{
		{"false; exit", 1, true},
		{"exit -1", 255, true},
		{"exit 258", 2, true},
		{"exit 4 5", 1, false},
		{"exit bad", 2, true},
		{"echo $((1/0))", 1, false},
	} {
		sh := fixtureShell(t)
		got := sh.Execute(t.Context(), tc.cmd)
		if got.Status != tc.status || got.Close != tc.close || sh.Status != tc.status {
			t.Fatalf("%q: %+v, retained %d", tc.cmd, got, sh.Status)
		}
		if !tc.close {
			if blank := sh.Execute(t.Context(), "# next"); blank.Status != tc.status || blank.Stderr != "" {
				t.Fatal("comment altered shell status")
			}
			if result := sh.Execute(t.Context(), "echo $?"); result.Stdout != "1\n" {
				t.Fatalf("incorrect last status: %+v", result)
			}
		}
	}
}

func TestSSHReadCommandStatusMatchesEvidence(t *testing.T) {
	control := &capturedControl{}
	client, cancel, key := newPTYClientWithControl(t, control)
	defer cancel()
	expected := map[string]struct {
		stdout string
		status int
	}{
		"printf 'a\\nb' | tail -n1": {"b", 0},
		"wc -l /missing":            {"", 1},
		"ls --invalid":              {"", 2},
		"unknown-command":           {"", 127},
	}
	for cmd, want := range expected {
		session, err := client.NewSession()
		if err != nil {
			t.Fatal(err)
		}
		out, err := session.Output(cmd)
		_ = session.Close()
		var exit *ssh.ExitError
		if string(out) != want.stdout || (want.status == 0 && err != nil) || (want.status != 0 && (!errors.As(err, &exit) || exit.ExitStatus() != want.status)) {
			t.Fatalf("%q: output %q, error %v", cmd, out, err)
		}
	}
	control.mu.Lock()
	defer control.mu.Unlock()
	for _, item := range control.observations {
		record, err := evidence.Open(key, item.Evidence)
		if err != nil {
			t.Fatal(err)
		}
		if record.Terminal == nil {
			continue
		}
		capture := record.Terminal
		if want, ok := expected[capture.Stdin]; ok {
			if capture.ExitStatus != want.status || capture.Stdout != want.stdout || (capture.Stderr != "") != (want.status != 0) {
				t.Fatal("SSH response and synthetic evidence differ")
			}
			delete(expected, capture.Stdin)
		}
	}
	if len(expected) != 0 {
		t.Fatalf("missing command evidence: %d", len(expected))
	}
}
