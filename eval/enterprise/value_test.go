package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

func TestValueCLI(t *testing.T) {
	run := func(in string, code int) string {
		t.Helper()
		var out bytes.Buffer
		if rc := runValue(strings.NewReader(in), &out, time.Now()); rc != code || code == 2 && out.Len() != 0 {
			t.Fatal(rc, code, out.Len())
		}
		return out.String()
	}
	seed := run(`{"mode":"sample","source":"synthetic"}`, 0)
	got := run(seed, 0)
	if got != run(`{"source":"synthetic","mode":"demo"}`, 0) {
		t.Fatal("fixture roundtrip")
	}
	var report enterprise.ValueReport
	if json.Unmarshal([]byte(got), &report) != nil || report.Replayed != 200 || report.Authorized {
		t.Fatal("bad CLI report")
	}
	for _, change := range [][2]string{
		{`"review_minutes":2`, `"REVIEW_MINUTES":2`},
		{`"review_minutes":2,`, ``},
		{`"retention_millicny":5`, `"retention_millicny":null`},
		{`"review_minutes":2`, `"review_minutes":2,"review_minutes":3`},
		{`"mode":"replay"`, `"mode":"replay","customer_data":true`},
		{`"source":"synthetic"`, `"source":"site"`},
	} {
		invalid := strings.Replace(seed, change[0], change[1], 1)
		if invalid == seed {
			t.Fatal("missing test input")
		}
		run(invalid, 2)
	}
}
