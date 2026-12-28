package app

import (
	"errors"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"os"
	"testing"
)

func updateWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := privatefile.WriteExclusive(path, data); err != nil {
		t.Fatal(err)
	}
}

func updateRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
