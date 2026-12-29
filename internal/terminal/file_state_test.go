package terminal

import (
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"
)

func TestFileStateConnectionAndOwner(t *testing.T) {
	root := fixtureShell(t)
	other := NewShell(root.Persona, root.Tree, "root", nil)
	deploy := NewShell(root.Persona, root.Tree, "deploy", nil)
	fresh := NewShell(root.Persona, NewTree(root.Persona), "root", nil)
	run := func(s *Shell, command string) string {
		t.Helper()
		result := s.Execute(t.Context(), command)
		if result.Status != 0 {
			t.Fatalf("%q: %+v", command, result)
		}
		return result.Stdout
	}
	run(root, "mkdir /tmp/draft; echo first > /tmp/draft/note")
	if text := run(other, "cat /tmp/draft/note"); text != "first\n" {
		t.Fatalf("cross-channel content: %q", text)
	}
	if got := fresh.Execute(t.Context(), "cat /tmp/draft/note"); got.Status == 0 {
		t.Fatal("connection-private file visible after reconnect")
	}
	for _, cmd := range []string{"ls -l /srv/app/config.json", "ls -l /tmp/draft/note", "ls -ld /tmp/draft", "ls -l /home/deploy/.bash_history"} {
		if owner, viewer := run(root, cmd), run(deploy, cmd); owner != viewer {
			t.Errorf("%q changed with observer: %q vs %q", cmd, owner, viewer)
		}
	}
	if got := run(root, "ls -l /home/deploy/.bash_history"); !strings.Contains(got, " deploy deploy ") {
		t.Errorf("incorrect home owner: %q", got)
	}
	for _, cmd := range []string{"echo overwritten > /tmp/draft/note", "touch /tmp/draft/new", "rm -r /tmp/draft"} {
		if got := deploy.Execute(t.Context(), cmd); got.Status == 0 {
			t.Fatalf("%q allowed a different role to mutate the draft", cmd)
		}
	}
	if got := run(other, "cat /tmp/draft/note"); got != "first\n" {
		t.Fatalf("draft changed after rejected writes: %q", got)
	}
	run(deploy, "touch /tmp/own")
	run(root, "echo updated > /tmp/own")
	if got := run(deploy, "ls -l /tmp/own"); !strings.Contains(got, " deploy deploy ") {
		t.Errorf("write replaced original owner: %q", got)
	}
}

func TestFileStateQuotaAndAtomicity(t *testing.T) {
	s := fixtureShell(t)
	tree := s.Tree
	for _, cmd := range []string{"touch /tmp/partial /etc/hostname", "touch -invalid /tmp/unknown", "mkdir -bad /tmp/unknown", "rm -r /srv/app"} {
		files, dirs := maps.Clone(tree.Files), maps.Clone(tree.Dirs)
		got := s.Execute(t.Context(), cmd)
		if got.Status == 0 || !maps.Equal(tree.Files, files) || !maps.Equal(tree.Dirs, dirs) {
			t.Fatalf("%q: accepted invalid operation or committed partial changes: %+v", cmd, got)
		}
	}
	for n := 0; len(tree.Files)+len(tree.Dirs) < MaxEntries; n++ {
		if err := tree.Write(fmt.Sprintf("/tmp/file-%d", n), "", "root", false); err != nil {
			t.Fatal(err)
		}
	}
	if err := tree.Write("/tmp/excess", "extra", "root", false); err != errQuota {
		t.Fatalf("file + directory limit ignored: %v", err)
	}
	if err := tree.Write("/tmp/file-0", "ok", "root", false); err != nil {
		t.Fatalf("existing empty file counted as new: %v", err)
	}
	if err := tree.Write("/tmp/file-0", strings.Repeat("x", FileBytes), "root", true); err != errQuota || tree.Files["/tmp/file-0"] != "ok" {
		t.Fatalf("failed append changed file: %v", err)
	}
	if got := s.Execute(t.Context(), "rm /tmp/file-0 /tmp/absent"); got.Status == 0 || tree.Files["/tmp/file-0"] != "ok" {
		t.Fatalf("partial removal: %+v", got)
	}
}

func TestFileStateTimeAndRevision(t *testing.T) {
	s := fixtureShell(t)
	now := time.Date(2026, 11, 3, 14, 30, 0, 0, time.UTC)
	clock := &nodeClock{read: func() time.Time { return now }, boot: now.Add(-time.Hour)}
	tree := newTreeWithClock(s.Persona, clock)
	s.Tree = tree
	if result := s.Execute(t.Context(), "mkdir -p /tmp/review/a; echo hello > /tmp/review/a/note"); result.Status != 0 {
		t.Fatal(result)
	}
	const note = "/tmp/review/a/note"
	before := tree.fileState(note)
	if !before.overlay || before.created != now || before.modified != now || before.revision != 1 {
		t.Fatalf("new file metadata: %+v", before)
	}
	now = now.Add(35 * time.Minute)
	if err := tree.Write(note, "world", "root", true); err != nil {
		t.Fatal(err)
	}
	after := tree.fileState(note)
	if after.created != before.created || after.modified != now || after.revision != 2 || tree.fileState("/tmp/review/a").modified != before.created {
		t.Fatalf("append changed creation time or parent listing: %+v", after)
	}
	if got := s.Execute(t.Context(), "ls -l "+note); !strings.Contains(got.Stdout, "Nov  3 15:05") {
		t.Fatal(got)
	}
	now = now.Add(5 * time.Minute)
	for _, command := range []string{"touch " + note + " /etc/hostname", "rm -r /tmp/review /missing", "mkdir -p /tmp/staged /srv/invalid"} {
		saved := maps.Clone(tree.metadata)
		if got := s.Execute(t.Context(), command); got.Status == 0 || !maps.Equal(saved, tree.metadata) {
			t.Fatalf("failed batch changed metadata: %s %+v", command, got)
		}
	}
	if err := tree.Write(note, strings.Repeat("a", FileBytes), "root", true); err != errQuota || tree.fileState(note) != after {
		t.Fatalf("failed append changed metadata: %v", err)
	}
	if got := s.Execute(t.Context(), "rm -r /tmp/review"); got.Status != 0 || tree.fileState("/tmp").modified != now {
		t.Fatal(got)
	}
	for name := range tree.metadata {
		if strings.HasPrefix(name, "/tmp/review") {
			t.Fatalf("orphaned metadata for %q", name)
		}
	}
}

func TestFileStateTreeByteBudget(t *testing.T) {
	tree := fixtureShell(t).Tree
	remaining := TreeBytes
	for _, text := range tree.Files {
		remaining -= len(text)
	}
	for n := 0; remaining > 0; n++ {
		size := min(remaining, FileBytes)
		if err := tree.Write(fmt.Sprintf("/tmp/page-%d", n), strings.Repeat("x", size), "root", false); err != nil {
			t.Fatal(err)
		}
		remaining -= size
	}
	saved := maps.Clone(tree.metadata)
	if err := tree.Write("/tmp/extra", "a", "root", false); err != errQuota || !maps.Equal(tree.metadata, saved) {
		t.Fatalf("tree quota failed: %v", err)
	}
	if _, exists := tree.Files["/tmp/extra"]; exists {
		t.Fatal("created file after quota denial")
	}
}
