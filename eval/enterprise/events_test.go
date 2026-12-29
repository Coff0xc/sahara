package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

const oldEvent = `{"event_id":"fe38cb04-b16a-4bd3-ab21-92d8d38a9a4e","sensor_id":"node-01-http","session_key":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","peer_ref":"bbbbbbbbbbbbbbbbbbbbbbbb","transport":"http","target":"status","method":"GET","evidence":"hidden_fixture"}`

type stoppedOutput struct{}

func (stoppedOutput) Write([]byte) (int, error) { return 0, errors.New("stopped") }

func TestEventReplayCLI(t *testing.T) {
	args := []string{"synthetic/apac/site-a/local", "lineage-a"}
	var out bytes.Buffer
	text := oldEvent + "\n" + oldEvent + "\n"
	if code := runEvents(args, strings.NewReader(text), &out); code != 0 {
		t.Fatal(code)
	}
	saved := out.String()
	out.Reset()
	if code := runEvents(args, strings.NewReader(text), &out); code != 0 || saved != out.String() {
		t.Fatal("non-deterministic restart")
	}
	out.Reset()
	text += strings.Replace(oldEvent, `"status"`, `"config"`, 1) + "\n"
	if code := runEvents(args, strings.NewReader(text), &out); code != 1 || strings.Contains(out.String(), "hidden_fixture") {
		t.Fatal(code)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	var report struct {
		Complete bool
		Counts   struct{ Accepted, Replayed, Quarantined, Alerts, Visitors int }
	}
	if len(lines) != 4 || json.Unmarshal([]byte(lines[3]), &report) != nil || !report.Complete || report.Counts.Accepted != 1 || report.Counts.Replayed != 1 || report.Counts.Quarantined != 1 || report.Counts.Alerts != 0 || report.Counts.Visitors != 0 {
		t.Fatal(report)
	}
	for _, bad := range []string{"", text + "{", text + "null", text + strings.Repeat(" ", (1<<20)+3)} {
		out.Reset()
		if code := runEvents(args, strings.NewReader(bad), &out); code != 2 || strings.Contains(out.String(), `"complete":true`) {
			t.Fatal("invalid input marked complete", code)
		}
	}
	for _, args := range [][]string{nil, {"bad", "lineage-a"}, {args[0], "bad/path"}} {
		if code := runEvents(args, strings.NewReader(text), io.Discard); code != 2 {
			t.Fatal(code)
		}
	}
	if code := runEvents(args, strings.NewReader(text), stoppedOutput{}); code != 2 {
		t.Fatal(code)
	}
}
