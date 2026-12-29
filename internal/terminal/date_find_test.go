package terminal

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestDateUnixAndRejectedFormat(t *testing.T) {
	s := fixtureShell(t)
	fixed := time.Date(2026, 1, 1, 8, 0, 0, 0, time.FixedZone("LOCAL", 8*60*60))
	s.Tree = newTreeWithClock(s.Persona, &nodeClock{read: func() time.Time { return fixed }, boot: fixed.Add(-time.Hour)})
	r := s.Execute(t.Context(), "date +%s")
	got, err := strconv.ParseInt(strings.TrimSuffix(r.Stdout, "\n"), 10, 64)
	if err != nil || r.Status != 0 || r.Stdout != "1767225600\n" || got != fixed.Unix() {
		t.Errorf("invalid current Unix timestamp: %+v", r)
	}
	for cmd, want := range map[string]string{
		"date":                         "Thu Jan  1 08:00:00 LOCAL 2026\n",
		"date -u":                      "Thu Jan  1 00:00:00 UTC 2026\n",
		"date --utc '+%F %T %z %Z %%'": "2026-01-01 00:00:00 +0000 UTC %\n",
	} {
		if r := s.Execute(t.Context(), cmd); r.Status != 0 || r.Stdout != want || r.Stderr != "" {
			t.Errorf("%s: %+v, want %q", cmd, r, want)
		}
	}
	for _, cmd := range []string{"date +%Q", "date --bad", "date +%s +%s", "date tomorrow", "date +%"} {
		r := s.Execute(t.Context(), cmd+" > /tmp/bad-time")
		if _, wrote := s.Tree.Files["/tmp/bad-time"]; wrote || r.Status == 0 || r.Stderr == "" || r.Stdout != "" {
			t.Fatalf("%s must reject without writing: %+v", cmd, r)
		}
	}
}

func TestFindTypeNameAndRejection(t *testing.T) {
	s := fixtureShell(t)
	if r := s.Execute(t.Context(), "mkdir -p /tmp/orders/old; touch /tmp/orders/a.txt; touch /tmp/orders/old/b.csv; cd /tmp/orders"); r.Status != 0 {
		t.Fatal(r)
	}
	for _, tc := range []struct{ cmd, want string }{
		{"find /tmp/orders -type f", "/tmp/orders/a.txt\n/tmp/orders/old/b.csv\n"},
		{"find . -type d", "/tmp/orders\n/tmp/orders/old\n"},
		{"find -type f -name '*.txt'", "/tmp/orders/a.txt\n"},
		{"find /tmp/orders -name '?.csv' -type f", "/tmp/orders/old/b.csv\n"},
		{"find /tmp/orders/a.txt -type d", ""},
		{"find /tmp/orders -name '*.csv' -type d", ""},
		{"find /tmp/orders -name old", "/tmp/orders/old\n"},
	} {
		r := s.Execute(t.Context(), tc.cmd)
		if r.Status != 0 || r.Stderr != "" || r.Stdout != tc.want {
			t.Errorf("%s: %+v, want %q", tc.cmd, r, tc.want)
		}
	}
	for _, args := range []string{"-type", "-type x", "-name", "-maxdepth 1", "-name a -name b", "-type f -o -type d", "-type d -type f", "/tmp", "-name '['"} {
		r := s.Execute(t.Context(), "find . "+args+" > /tmp/rejected")
		if _, wrote := s.Tree.Files["/tmp/rejected"]; wrote || r.Status == 0 || r.Stdout != "" || r.Stderr == "" {
			t.Errorf("find . %s must reject without writing: %+v", args, r)
		}
	}
}
