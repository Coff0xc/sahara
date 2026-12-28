package app

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Coff0xc/sahara/internal/control"
)

type wizardInstallSession struct {
	*wizardInstall
	checked string
	result  error
}

func runWizardInstall(ctx context.Context, target, digest string, stdout io.Writer) error {
	source, err := os.Executable()
	if err != nil {
		return errWizardInstallPin
	}
	plan, err := prepareWizardInstall(ctx, target, source, digest)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	w := newSetupWizard("", nil, listener.Addr().String())
	w.install = &wizardInstallSession{wizardInstall: plan}
	if _, err := fmt.Fprintf(stdout, "仅安装当前程序  Sahara %s  %s/%s\n目标文件  %s\nSHA-256  %s\n请在本机浏览器打开完整链接。10 分钟内有效，请勿分享。确认前可按 Ctrl+C 退出。\nhttp://%s/#%x\n",
		control.Version, runtime.GOOS, runtime.GOARCH, filepath.Join(target, wizardProgramName()), plan.digest, w.host, w.key); err != nil {
		return err
	}
	err = w.serve(ctx, listener)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.install.result != nil {
		return w.install.result
	}
	if !w.finished {
		return errors.Join(errWizardInstallCancelled, err)
	}
	_, outErr := fmt.Fprintf(stdout, "程序已安装并核验。尚未创建站点或启动任何服务。\n请在新程序目录打开终端，运行 %s wizard --site '站点完整路径'，用程序目录之外的全新路径替换示例。\n", portableProgram(runtime.GOOS == "windows"))
	return errors.Join(err, outErr)
}

// No client-selected paths, program bytes, digests or install options. The
// signed confirmation must refer to this session's latest completed check.
func (w *setupWizard) installAction(out http.ResponseWriter, r *http.Request, fields map[string]json.RawMessage) {
	var action, nonce, checked string
	if json.Unmarshal(fields["action"], &action) != nil || json.Unmarshal(fields["nonce"], &nonce) != nil {
		out.WriteHeader(http.StatusBadRequest)
		return
	}
	raw, err := hex.DecodeString(nonce)
	if err != nil || len(raw) != 16 || nonce != hex.EncodeToString(raw) {
		out.WriteHeader(http.StatusBadRequest)
		return
	}
	switch action {
	case "check", "cancel":
		if len(fields) != 2 {
			out.WriteHeader(http.StatusBadRequest)
			return
		}
	case "install":
		if len(fields) != 4 || !bytes.Equal(fields["approved"], []byte("true")) ||
			json.Unmarshal(fields["checked_nonce"], &checked) != nil || checked == "" {
			out.WriteHeader(http.StatusBadRequest)
			return
		}
	default:
		out.WriteHeader(http.StatusBadRequest)
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.finished || !time.Now().Before(w.expires) || len(w.seen) >= 128 {
		out.WriteHeader(http.StatusGone)
		return
	}
	if w.seen[nonce] {
		wizardReply(out, http.StatusConflict, "repeat")
		return
	}
	w.seen[nonce] = true
	session := w.install
	ctx, cancel := context.WithDeadline(r.Context(), w.expires)
	defer cancel()
	switch action {
	case "check":
		session.result = session.inspect(ctx)
		if session.result == nil {
			session.checked = nonce
			out.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(out).Encode(map[string]string{
				"status": "checked", "version": control.Version, "platform": runtime.GOOS + "/" + runtime.GOARCH,
				"target": filepath.Join(session.dir, wizardProgramName()), "sha256": session.digest,
			})
			return
		}
	case "cancel":
		session.result = errWizardInstallCancelled
	case "install":
		if checked != session.checked {
			wizardReply(out, http.StatusConflict, "recheck")
			return
		}
		session.result = session.install(ctx)
	}
	w.finished = true
	defer close(w.done)
	switch session.result {
	case nil:
		wizardReply(out, http.StatusCreated, "installed")
	case errWizardInstallCancelled:
		wizardReply(out, http.StatusOK, "cancelled")
	default:
		out.Header().Set("Content-Type", "application/json")
		out.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(out).Encode(map[string]string{"status": "failed", "message": session.result.Error()})
	}
}
