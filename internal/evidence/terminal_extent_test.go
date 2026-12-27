package evidence

import (
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/google/uuid"
)

func TestTerminalExtentAndRedaction(t *testing.T) {
	key, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	if TerminalExtent(model.Evidence{Version: 2, Terminal: &model.TerminalCapture{}}) != "unknown" {
		t.Fatal("legacy recording treated as complete")
	}
	for _, tc := range []struct {
		rec           *model.TerminalCapture
		extent        string
		outputClipped bool
	}{
		{nil, "absent", false},
		{&model.TerminalCapture{MetadataOnly: true}, "metadata_only", false},
		{&model.TerminalCapture{Stdin: "token=synthetic_marker", Stdout: strings.Repeat("x", 2048)}, "checked", false},
		{&model.TerminalCapture{Stdin: strings.Repeat("日", 400)}, "clipped", false},
		{&model.TerminalCapture{CWD: strings.Repeat("a", 257)}, "clipped", false},
		{&model.TerminalCapture{Stdout: strings.Repeat("x", 2049)}, "clipped", true},
		{&model.TerminalCapture{Stderr: strings.Repeat("日", 800)}, "clipped", true},
		{&model.TerminalCapture{OutputTruncated: true}, "clipped", true},
	} {
		s, err := Capture(key, "192.0.2.8", "ssh", "SSH command", "synthetic", uuid.New(), "edge-01-ssh", tc.rec)
		if err != nil {
			t.Fatal(err)
		}
		got, err := Open(key, s)
		if err != nil || TerminalExtent(got) != tc.extent {
			t.Fatal(TerminalExtent(got), err)
		}
		if got.Terminal != nil && (got.Terminal.OutputTruncated != tc.outputClipped || strings.Contains(got.Terminal.Stdin, "synthetic_marker")) {
			t.Fatal("incorrect clipping or redaction")
		}
	}
}
