package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/control"
)

func TestReceiverStagesCLI(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	var first []byte
	for _, name := range []string{"sample", "sample-issues"} {
		path := filepath.Join(t.TempDir(), "test-pins")
		var materials, out bytes.Buffer
		if runReceiverStages([]string{name, path}, nil, &materials, now) != 0 || materials.Len() == 0 {
			t.Fatal(name)
		}
		if runReceiverStages([]string{name, path}, nil, &out, now) != 2 {
			t.Fatal("overwrote private pins")
		}
		check := func(raw []byte, want int) {
			t.Helper()
			out.Reset()
			code := runReceiverStages([]string{"check", path}, bytes.NewReader(raw), &out, now)
			if code != want {
				t.Fatal("exit", code, "want", want)
			}
			if code == 2 && out.Len() != 0 {
				t.Fatal("partial ledger")
			}
		}
		want := 0
		if first != nil {
			check(first, 2)
			want = 1
		} else {
			first = materials.Bytes()
		}
		check(materials.Bytes(), want)
		var got control.ReceiverStageReview
		if json.Unmarshal(out.Bytes(), &got) != nil || got.Met != (want == 0) || got.Field || got.Human || got.Send || len(got.Receivers) != 2 || !got.Receivers[0].Met ||
			got.Receivers[1].Met != (want == 0) || got.Receivers[1].Stages["signed"].Due != 100 {
			t.Fatal("invalid aggregate")
		}
		check(bytes.Replace(materials.Bytes(), []byte(`"ticket"`), []byte(`"received"`), 1), 2)
		if err := os.Rename(filepath.Join(path, "sahara-receiver-pins.json"), filepath.Join(path, "archived.json")); err != nil {
			t.Fatal(err)
		}
		check(materials.Bytes(), 2)
	}
	if runReceiverStages([]string{"sample", "relative"}, nil, &bytes.Buffer{}, now) != 2 {
		t.Fatal("relative trust directory")
	}
}
