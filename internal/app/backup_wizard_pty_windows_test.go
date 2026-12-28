package app

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

type backupKeypress struct{ prompt, answer string }

// Only fixed classifications may leave the isolated console. Paths, home
// names and receipts are private even for an unsuccessful synthetic run.
func backupConsoleFailure(raw []byte) string {
	for _, pair := range []struct{ marker, code string }{
		{"请使用站点和程序之外", "destination_policy"},
		{"请选择个人主目录", "reserved_destination"},
		{"没有通过私有权限", "directory_permissions"},
		{"请指定完整的本机", "invalid_path"},
		{"无法确认当前站点", "not_stopped"},
		{"系统临时目录不适合", "temporary_directory"},
		{"材料或目录已变化", "changed"},
		{"无法核验备份", "verification"},
		{"选项无效", "invalid_choice"},
		{"已取消", "cancelled"},
	} {
		if bytes.Contains(raw, []byte(pair.marker)) {
			return pair.code
		}
	}
	return "early_exit"
}

// Operate only a new, private ConPTY. Neither the desktop console nor its
// input is inherited. Send one answer after each expected prompt. Never
// print the terminal transcript, including on failure or timeout.
func backupTestConsole(t *testing.T, binary, home string, env, args []string, steps ...backupKeypress) string {
	t.Helper()
	ptyIn, keyboard, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer ptyIn.Close()
	defer keyboard.Close()
	screen, ptyOut, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer screen.Close()
	defer ptyOut.Close()
	var console windows.Handle
	if err := windows.CreatePseudoConsole(windows.Coord{X: 240, Y: 40}, windows.Handle(ptyIn.Fd()), windows.Handle(ptyOut.Fd()), 0, &console); err != nil {
		t.Fatal("cannot create isolated test console", err)
	}
	defer func() {
		if console != 0 {
			windows.ClosePseudoConsole(console)
		}
	}()

	// Drain output concurrently, including during ClosePseudoConsole, so a
	// slow consumer cannot block either the process or console shutdown.
	prompts := make(chan int, len(steps))
	// A prompt may span several ConPTY paint operations, especially after
	// the window scrolls. A partial final line is not an input-ready signal.
	const exitPrompt = "按回车退出。"
	painted := make(chan struct{}, 1)
	result := make(chan []byte, 1)
	go func() {
		const max = 64 << 10
		var transcript []byte
		var buf [4096]byte
		next, offset := 0, 0
		for {
			n, err := screen.Read(buf[:])
			if n > 0 {
				select {
				case painted <- struct{}{}:
				default:
				}
			}
			if len(transcript) < max {
				transcript = append(transcript, buf[:n]...)
				if next < len(steps) {
					marker := []byte(steps[next].prompt)
					if steps[next].prompt == "按回车退出" {
						marker = []byte(exitPrompt)
					}
					if i := bytes.Index(transcript[offset:], marker); i >= 0 {
						offset += i + len(marker)
						prompts <- next
						next++
					} else if bytes.Contains(transcript[offset:], []byte(exitPrompt)) {
						// The menu is already waiting to close after an error.
						// Acknowledge only this exit, never a missing confirmation.
						prompts <- -1
						next = len(steps)
					}
				}
			}
			if err != nil {
				result <- transcript
				return
			}
		}
	}()

	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		t.Fatal(err)
	}
	defer attrs.Delete()
	// HPCON is an opaque pointer passed by value for this particular
	// attribute. x/sys exposes that same pointer-sized value as a Handle.
	opaque := *(*unsafe.Pointer)(unsafe.Pointer(&console))
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, opaque, unsafe.Sizeof(console)); err != nil {
		t.Fatal(err)
	}
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	// Prevent Windows from duplicating go test's redirected standard
	// streams. Null handles let ConPTY supply all three terminal streams.
	// https://github.com/microsoft/terminal/issues/11276
	si.Flags = windows.STARTF_USESTDHANDLES
	ptr := func(s string) *uint16 {
		p, err := windows.UTF16PtrFromString(s)
		if err != nil {
			t.Fatal("invalid console fixture")
		}
		return p
	}
	block := utf16.Encode([]rune(strings.Join(env, "\x00") + "\x00\x00"))
	line := windows.ComposeCommandLine(append([]string{binary}, args...))
	var proc windows.ProcessInformation
	const flags = windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT
	if err := windows.CreateProcess(ptr(binary), ptr(line), nil, nil, false, flags, &block[0], ptr(home), &si.StartupInfo, &proc); err != nil {
		t.Fatal("cannot start isolated console child", err)
	}
	defer windows.CloseHandle(proc.Process)
	windows.CloseHandle(proc.Thread)
	ptyIn.Close()
	ptyOut.Close()
	exited := make(chan bool, 1)
	go func() {
		event, err := windows.WaitForSingleObject(proc.Process, windows.INFINITE)
		exited <- err == nil && event == windows.WAIT_OBJECT_0
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	sent := 0
	exitSent := false
	for {
		select {
		case i := <-prompts:
			if i < 0 || steps[i].prompt == "按回车退出" {
				// Allow the terminal to finish painting the complete exit line
				// before sending exactly one final Enter. Keep draining while
				// waiting. Never replay a command, path or confirmation.
				quiet := time.NewTimer(100 * time.Millisecond)
			waitPaint:
				for {
					select {
					case <-painted:
						quiet.Reset(100 * time.Millisecond)
					case <-quiet.C:
						break waitPaint
					case <-ctx.Done():
						quiet.Stop()
						break waitPaint
					}
				}
				if ctx.Err() != nil {
					continue
				}
				if n, err := keyboard.WriteString("\r"); err != nil || n != 1 {
					cancel()
				} else {
					exitSent = true
					if i >= 0 {
						sent++
					}
				}
				continue
			}
			if _, err := keyboard.WriteString(steps[i].answer + "\r"); err != nil {
				cancel()
				continue
			}
			sent++
		case ok := <-exited:
			if !ok {
				t.Fatal("failed waiting for isolated console")
			}
			windows.ClosePseudoConsole(console)
			console = 0
			var code uint32
			exitErr := windows.GetExitCodeProcess(proc.Process, &code)
			select {
			case raw := <-result:
				if exitErr != nil || code != 0 || sent != len(steps) {
					t.Fatalf("isolated console %s after prompt %d of %d, exit=%d", backupConsoleFailure(raw), sent, len(steps), code)
				}
				if len(raw) >= 64<<10 {
					t.Fatal("unexpected console output volume")
				}
				return string(raw)
			case <-ctx.Done():
				t.Fatal("timed out draining isolated console")
			}
		case <-ctx.Done():
			// Only the test's child handle is eligible for cancellation.
			var code uint32
			active := windows.GetExitCodeProcess(proc.Process, &code) == nil && code == 259 // STILL_ACTIVE
			windows.TerminateProcess(proc.Process, 1)
			<-exited
			t.Fatalf("isolated console stopped at prompt %d of %d (exit_enter_sent=%t active=%t)", sent, len(steps), exitSent, active)
		}
	}
}
