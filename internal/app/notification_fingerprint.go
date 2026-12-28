package app

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/Coff0xc/sahara/internal/notify"
	"golang.org/x/term"
)

const notificationFingerprintUsage = "sahara notification-fingerprint webhook|slack|teams_card|wecom [--stdin]"

func runNotificationFingerprint(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		_, err := fmt.Fprintln(stdout, notificationFingerprintUsage+"\nRead one exact HTTPS address, or just the WeCom key for wecom. Input is hidden on a terminal. Use --stdin only for a private pipe. Outputs the address SHA-256 without connecting.")
		return err
	}
	if len(args) < 1 || len(args) > 2 || len(args) == 2 && args[1] != "--stdin" {
		return errors.New(notificationFingerprintUsage)
	}
	prompt := "HTTPS destination (hidden)"
	switch args[0] {
	case "wecom":
		prompt = "WeCom key only (hidden)"
	case "webhook", "slack", "teams_card":
	default:
		return errors.New(notificationFingerprintUsage)
	}
	file, isFile := stdin.(*os.File)
	terminal := isFile && term.IsTerminal(int(file.Fd()))
	piped := len(args) == 2
	if terminal == piped {
		return errors.New("use a terminal for hidden input or --stdin with a private pipe")
	}
	if piped && isFile {
		info, err := file.Stat()
		if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
			return errors.New("use --stdin with a private pipe")
		}
	}
	var raw []byte
	var err error
	if piped {
		raw, err = io.ReadAll(io.LimitReader(stdin, 2051))
	} else {
		fmt.Fprint(stderr, prompt+": ")
		raw, err = term.ReadPassword(int(file.Fd()))
		fmt.Fprintln(stderr)
	}
	defer clear(raw)
	if err != nil || len(raw) > 2050 {
		return errors.New("could not read one destination")
	}
	if piped && bytes.HasSuffix(raw, []byte("\n")) {
		raw = bytes.TrimSuffix(raw[:len(raw)-1], []byte("\r"))
	}
	result, err := notify.DestinationFingerprint(args[0], raw)
	if err != nil {
		return errors.New("invalid notification destination for this format")
	}
	_, err = fmt.Fprintln(stdout, result)
	return err
}
