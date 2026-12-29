package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestInquiryCLI(t *testing.T) {
	var out bytes.Buffer
	for _, bad := range []string{
		`{"source":"production","mode":"demo"}`,
		`{"source":"synthetic","mode":"demo","export":true}`,
		`{"source":"synthetic","mode":"compare","comparisons":["","complete"]}`,
		`{"source":"synthetic","mode":"compare","comparisons":["complete","not-supported"]}`,
	} {
		if runInquiry(strings.NewReader(bad), &out, time.Time{}) != 2 || out.Len() != 0 {
			t.Fatal("rejected input emitted data")
		}
	}
	if runInquiry(strings.NewReader(`{"source":"synthetic","mode":"demo"}`), &out, time.Time{}) != 0 || strings.Count(out.String(), `"person_confirmed":false`) != 9 || !strings.Contains(out.String(), `"field_authorized":false`) || strings.Contains(out.String(), "References") {
		t.Fatal("demo")
	}
}
