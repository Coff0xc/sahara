package app

import (
	"encoding/binary"
	"errors"
	"strings"
	"testing"
	"unicode/utf16"

	"golang.org/x/sys/windows/registry"
)

type simulatedLoginKey struct {
	body []byte
	kind uint32
	fail bool
}

func (v *simulatedLoginKey) GetValue(_ string, b []byte) (int, uint32, error) {
	if v.body == nil {
		return 0, 0, registry.ErrNotExist
	}
	if len(v.body) > len(b) {
		return len(v.body), v.kind, registry.ErrShortBuffer
	}
	return copy(b, v.body), v.kind, nil
}
func (v *simulatedLoginKey) SetStringValue(_ string, s string) error {
	if v.fail {
		return errors.New("simulated failure")
	}
	v.body = nil
	v.kind = registry.SZ
	for _, ch := range utf16.Encode([]rune(s + "\x00")) {
		v.body = binary.LittleEndian.AppendUint16(v.body, ch)
	}
	return nil
}
func (v *simulatedLoginKey) DeleteValue(_ string) error {
	if v.fail {
		return errors.New("simulated failure")
	}
	v.body = nil
	return nil
}

func TestSiteAutostartWindowsSimulatedKey(t *testing.T) {
	entry, err := loginRegistration(loginWindows, `C:\本机 #1`, `C:\用户\程序\Sahara.exe`, strings.Repeat("f", 32))
	if err != nil {
		t.Fatal(err)
	}
	key := &simulatedLoginKey{}
	const name = "synthetic item"
	if err := changeLoginKey(key, name, loginEntry{}, entry); err != nil {
		t.Fatal(err)
	}
	if got, err := readLoginKey(key, name); err != nil || got != entry {
		t.Fatal("registration readback", err)
	}
	if err := changeLoginKey(key, name, loginEntry{}, entry); !errors.Is(err, errLoginConflict) {
		t.Fatal("concurrent insert accepted")
	}
	key.fail = true
	if err := changeLoginKey(key, name, entry, loginEntry{}); !errors.Is(err, errLoginIO) {
		t.Fatal("ignored access failure")
	}
	key.fail = false
	good := append([]byte(nil), key.body...)
	key.kind = registry.EXPAND_SZ
	if err := changeLoginKey(key, name, entry, loginEntry{}); !errors.Is(err, errLoginConflict) {
		t.Fatal("unexpected value type removed")
	}
	key.kind = registry.SZ
	for _, bad := range [][]byte{good[:len(good)-1], good[:len(good)-2], append(good, 1, 0, 0, 0), {0, 0xd8, 0, 0}, make([]byte, 524)} {
		key.body = bad
		if _, err := readLoginKey(key, name); !errors.Is(err, errLoginConflict) {
			t.Fatal("malformed value trusted", err)
		}
	}
	key.body = good
	if err := changeLoginKey(key, name, entry, loginEntry{}); err != nil || key.body != nil {
		t.Fatal("exact removal failed", err)
	}
}
