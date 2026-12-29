package terminal

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestServiceProjectionTransitions(t *testing.T) {
	scene := fixtureShell(t).Persona
	boot := time.Date(2026, 12, 31, 23, 58, 0, 0, time.UTC)
	now := boot.Add(3 * time.Minute)
	clock := &nodeClock{boot: boot, read: func() time.Time { return now }}
	stop := HTTPServiceChange{Revision: 2, EffectiveAt: boot.Add(time.Minute), Uncertain: true}
	start := HTTPServiceChange{Revision: 3, EffectiveAt: boot.Add(2 * time.Minute), Running: true}
	for _, tc := range []struct {
		name     string
		history  []HTTPServiceChange
		revision int
		running  bool
	}{
		{"boot", nil, 1, true},
		{"stopped", []HTTPServiceChange{stop}, 2, false},
		{"late and repeated", []HTTPServiceChange{start, stop, stop}, 3, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := scene.Files()
			snapshot, err := compileServices(scene, files, boot, now, tc.history)
			if err != nil {
				t.Fatal(err)
			}
			tree := newServiceTree(files, clock, snapshot)
			called := false
			s := NewShell(scene, tree, "deploy", func(context.Context, []string) (CommandResult, error) {
				called = true
				return CommandResult{}, nil
			})
			read := func(cmd string) string {
				t.Helper()
				r := s.Execute(t.Context(), cmd)
				if r.Status != 0 {
					t.Fatal(cmd, r)
				}
				return r.Stdout
			}
			var view serviceSnapshot
			if err := json.Unmarshal([]byte(read("cat "+serviceStatusFile)), &view); err != nil || view.Revision != tc.revision || !view.SSH.Running || view.HTTP.Running != tc.running {
				t.Fatal(err, view)
			}
			for _, service := range []serviceRecord{view.SSH, view.HTTP} {
				for _, file := range service.Config {
					if files[file] == "" {
						t.Fatalf("required file %s missing", file)
					}
				}
			}
			if !tc.running && (view.HTTP.PID != 0 || view.HTTP.Listener != "") {
				t.Fatal("inactive service has a process or a listener")
			}
			ps, ss := read("ps"), read("ss -lnt")
			if !strings.Contains(ps, "sshd") || !strings.Contains(ss, "0.0.0.0:2222 ") ||
				strings.Contains(ps, "nginx") != tc.running || strings.Contains(ss, "127.0.0.1:8080 ") != tc.running {
				t.Fatal(ps, ss)
			}
			log := read("cat " + serviceLogFile)
			if strings.Count(log, "source=synthetic") != tc.revision+1 ||
				(tc.revision > 1 && strings.Count(log, "2026-12-31T23:59:00Z source=synthetic event=nginx-2 running=false clock=uncertain") != 1) ||
				(tc.revision == 3 && !strings.HasSuffix(log, "2027-01-01T00:00:00Z source=synthetic event=nginx-3 running=true clock=node\n")) {
				t.Fatalf("inconsistent log: %q", log)
			}
			if got := s.Execute(t.Context(), "curl http://localhost/"); called != tc.running || (got.Status == 0) != tc.running {
				t.Fatal(got, called)
			}
			if got := s.Execute(t.Context(), "echo ignored > "+serviceLogFile); got.Status == 0 || read("cat "+serviceLogFile) != log {
				t.Fatal("visitor modified synthetic log")
			}
			for _, key := range []string{serviceStatusFile, serviceLogFile} {
				info := tree.fileState(key)
				if int(info.revision) != tc.revision || !info.modified.Equal(boot.Add(time.Duration(tc.revision-1)*time.Minute)) {
					t.Fatalf("incoherent metadata %s: %+v", key, info)
				}
			}
		})
	}
}

func TestServiceProjectionPreflight(t *testing.T) {
	scene := fixtureShell(t).Persona
	boot := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := boot.Add(time.Hour)
	for _, key := range []string{"/etc/passwd", "/etc/group", "/etc/nginx/nginx.conf", "/srv/app/config.json"} {
		files := scene.Files()
		delete(files, key)
		if _, err := compileServices(scene, files, boot, now, nil); err == nil || !strings.Contains(err.Error(), key) {
			t.Fatalf("missing dependency %s: %v", key, err)
		}
	}
	for _, changes := range [][]HTTPServiceChange{
		{{Revision: 2, EffectiveAt: now.Add(time.Second)}},
		{{Revision: 2, EffectiveAt: boot.Add(-time.Second)}},
		{{Revision: 3, EffectiveAt: now}},
		{{Revision: 2, EffectiveAt: now}, {Revision: 2, EffectiveAt: now, Running: true}},
		{{Revision: 2, EffectiveAt: now}, {Revision: 3, EffectiveAt: boot, Running: true}},
		make([]HTTPServiceChange, 33),
	} {
		if _, err := compileServices(scene, scene.Files(), boot, now, changes); err == nil {
			t.Fatal("accepted bad service transitions", changes)
		}
	}
}
