// Package recovery runs the offline field verifier packaged with the study CLI.
package recovery

import (
	"context"
	"embed"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

//go:embed site.py reconcile.py
var verifier embed.FS

// VerifySite never executes files from the supplied evidence directory. Its
// verifier returns a sanitized JSON decision even for failed or pending cases.
func VerifySite(root, pins, key, site, commit, binary string) ([]byte, int, error) {
	if root == "" || binary == "" || (key != "" && pins != "") {
		return nil, 0, errors.New("site evidence requires a root, the approved binary digest and at most one trust source")
	}
	dir, err := privatefile.MkdirTemp("", "sahara-site-")
	if err != nil {
		return nil, 0, err
	}
	defer os.RemoveAll(dir)
	for _, name := range []string{"site.py", "reconcile.py"} {
		data, err := verifier.ReadFile(name)
		if err != nil {
			return nil, 0, err
		}
		if err = privatefile.WriteExclusive(filepath.Join(dir, name), data); err != nil {
			return nil, 0, err
		}
	}
	args := []string{"-E", "-s", "-B", filepath.Join(dir, "site.py"), "--root", root, "--site", site, "--commit", commit, "--binary-sha256", binary}
	if pins != "" {
		args = append(args, "--pins", pins)
	}
	if key != "" {
		args = append(args, "--review-key", key)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	interpreter := "python3"
	if runtime.GOOS == "windows" {
		interpreter = "python"
	}
	cmd := exec.CommandContext(ctx, interpreter, args...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	raw, err := cmd.Output()
	var exit *exec.ExitError
	if err == nil {
		return raw, 0, nil
	}
	if errors.As(err, &exit) && len(raw) > 0 && (exit.ExitCode() == 1 || exit.ExitCode() == 2) {
		return raw, exit.ExitCode(), nil
	}
	return nil, 0, errors.New("cannot run offline site verifier with " + interpreter + ", check Python 3 and review key dependencies")
}
