package app

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

func TestNotificationFingerprintCLI(t *testing.T) {
	const synthetic = "11111111-2222-4333-8444-555555555555"
	for _, tc := range []struct{ template, raw, prefix string }{
		{"webhook", "https://example.invalid/%64emo", ""},
		{"teams_card", "https://example.invalid:8443/relay", ""},
		{"slack", "https://hooks.slack.com/services/test/fixture/synthetic", ""},
		{"wecom", synthetic, "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key="},
	} {
		for _, eol := range []string{"", "\n", "\r\n"} {
			var out, diag bytes.Buffer
			err := runNotificationFingerprint([]string{tc.template, "--stdin"}, strings.NewReader(tc.raw+eol), &out, &diag)
			if err != nil || out.String() != fmt.Sprintf("%x\n", sha256.Sum256([]byte(tc.prefix+tc.raw))) || diag.Len() != 0 {
				t.Fatal(tc.template, "unexpected address digest")
			}
		}
	}
	for _, tc := range []struct {
		args  []string
		input string
	}{
		{[]string{"wecom"}, synthetic},
		{[]string{"wecom", "--stdin"}, "https://example.invalid/?key=" + synthetic},
		{[]string{"wecom", "--stdin"}, synthetic + "\n\n"},
		{[]string{"wecom", synthetic}, synthetic},
		{[]string{synthetic, "--stdin"}, synthetic},
		{[]string{"email", "--stdin"}, synthetic},
		{[]string{"webhook", "--stdin"}, "https://example.invalid/?key=" + synthetic},
		{[]string{"webhook", "--stdin"}, "https://example.invalid/" + strings.Repeat("a", 2051)},
		{[]string{"webhook", "--stdin"}, "https://example.invalid/" + synthetic + "\r"},
		{[]string{"webhook", "--stdin"}, "https://" + synthetic + "@example.invalid/"},
		{[]string{"slack", "--stdin"}, "https://example.invalid/" + synthetic},
	} {
		var out, diag bytes.Buffer
		err := runNotificationFingerprint(tc.args, strings.NewReader(tc.input), &out, &diag)
		if err == nil || strings.Contains(err.Error()+diag.String(), synthetic) || out.Len() != 0 {
			t.Fatal("invalid input accepted or echoed")
		}
	}
	path := filepath.Join(siteSnapshotFolder(t), "synthetic-input.txt")
	if err := privatefile.WriteExclusive(path, []byte(synthetic)); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var out, diag bytes.Buffer
	if err := runNotificationFingerprint([]string{"wecom", "--stdin"}, file, &out, &diag); err == nil || out.Len() != 0 || diag.Len() != 0 {
		t.Fatal("regular file accepted as a private pipe")
	}
	if position, err := file.Seek(0, io.SeekCurrent); err != nil || position != 0 {
		t.Fatal("refused regular file was read")
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if _, err := writer.WriteString(synthetic + "\r\n"); err != nil {
		writer.Close()
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := runNotificationFingerprint([]string{"wecom", "--stdin"}, reader, &out, &diag); err != nil ||
		out.String() != fmt.Sprintf("%x\n", sha256.Sum256([]byte("https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key="+synthetic))) || diag.Len() != 0 {
		t.Fatal("synthetic local pipe failed")
	}
}
