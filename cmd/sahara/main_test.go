package main

import (
	"bufio"
	"bytes"
	"slices"
	"strings"
	"testing"
)

func TestWindowsMenu(t *testing.T) {
	for input, want := range map[string][]string{
		"1\r\n": {"local"}, "2\n": {"local", "--show-path"}, "3\n": {"help"},
		"4\r\n": {"self-test"}, " 5 \n": {"local", "--status"}, "6\n": {"local", "--doctor"},
		"7\n": {"local", "--sample"}, "7 --site other\n": nil,
		"8\n": {existingSiteMenu}, "8 --site other\n": nil,
		"9\n": {"backup-wizard"}, "9 --site other\n": nil,
		"10\r\n": {"upgrade-wizard"}, "10 --site other\n": nil, "11\n": nil,
		"\r\n": nil, "1": nil, "1 --site test\n": nil, "4 --output file\n": nil,
	} {
		var out bytes.Buffer
		if got := chooseWindowsCommand(bufio.NewReader(strings.NewReader(input)), &out); !slices.Equal(got, want) || !strings.Contains(out.String(), "个人站点") {
			t.Fatalf("menu returned %v", got)
		}
		for _, label := range []string{"设备自检", "查看运行状态", "停机检查", "指定已有站点", "停机备份", "停机升级", "直接回车退出"} {
			if !strings.Contains(out.String(), label) {
				t.Fatal("missing menu guidance", label)
			}
		}
	}
}

type menuInputRead func([]byte) (int, error)

func (f menuInputRead) Read(p []byte) (int, error) { return f(p) }

func TestWindowsMenuExitInputOrder(t *testing.T) {
	const complete = "\n按回车退出。\n"
	var out bytes.Buffer
	// Menu dispatch must preserve already-buffered console input. The
	// completion prompt consumes exactly one line, even with CRLF input.
	in := bufio.NewReader(strings.NewReader("10\r\n\r\nnext\r\n"))
	if !slices.Equal(chooseWindowsCommand(in, &out), []string{"upgrade-wizard"}) || in.Buffered() == 0 {
		t.Fatal("menu did not preserve buffered input")
	}
	waitForReturn(in, &out)
	if line, err := in.ReadString('\n'); err != nil || line != "next\r\n" || !strings.HasSuffix(out.String(), complete) {
		t.Fatal("completion consumed unexpected input")
	}
	// A user responding after seeing the complete prompt must only be
	// asked for one Enter. No flush, earlier read or second key is needed.
	out.Reset()
	calls := 0
	in = bufio.NewReader(menuInputRead(func(p []byte) (int, error) {
		calls++
		if calls != 1 || out.String() != complete {
			t.Fatal("exit input requested before full prompt or more than once")
		}
		return copy(p, "\r\n"), nil
	}))
	waitForReturn(in, &out)
	if calls != 1 || in.Buffered() != 0 {
		t.Fatal("one Enter did not finish the completion prompt")
	}
}
