package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/config"
)

//go:embed wizardweb/index.html wizardweb/site.css wizardweb/language.js wizardweb/wizard.js wizardweb/install.html wizardweb/install.js
var wizardAssets embed.FS

const wizardLifetime = 10 * time.Minute

// A wizard is bound to one CLI-selected destination and one loopback origin.
// It accepts a bounded number of unique signed requests and creates at most
// one site or one program copy. The launch key is never placed in an HTTP
// response or a cookie. The two modes have disjoint API and asset routes.
type setupWizard struct {
	root, host string
	parent     os.FileInfo
	key        [32]byte
	expires    time.Time
	done       chan struct{}

	mu       sync.Mutex
	seen     map[string]bool
	finished bool
	passed   bool
	personal bool
	install  *wizardInstallSession
}

type wizardRequest struct {
	Action          string `json:"action"`
	Nonce           string `json:"nonce"`
	Node            string `json:"node_id"`
	Control         int    `json:"control_port"`
	HTTP            int    `json:"http_port"`
	SSH             int    `json:"ssh_port"`
	RequireApproval bool   `json:"require_evidence_approval,omitempty"`
	EnableMCP       bool   `json:"enable_mcp,omitempty"`
	SensorHTTPS     bool   `json:"sensor_https,omitempty"`
}

func runWizard(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	return runWizardMode(ctx, args, stdout, stderr, false)
}

func runWizardMode(ctx context.Context, args []string, stdout, stderr io.Writer, personal bool) error {
	flags := flag.NewFlagSet("wizard", flag.ContinueOnError)
	flags.SetOutput(stderr)
	site := flags.String("site", "", "new site directory under an existing parent")
	var target, digest string
	installOptions := func(dest *string) func(string) error {
		return func(s string) error {
			if *dest != "" || s == "" {
				return errWizardInstallUsage
			}
			*dest = s
			return nil
		}
	}
	flags.Func("install-dir", "new absolute directory for the current program only", installOptions(&target))
	flags.Func("program-sha256", "independently approved SHA-256 of the program", installOptions(&digest))
	if err := flags.Parse(args); err != nil {
		return err
	}
	if target != "" || digest != "" {
		if personal || flags.NFlag() != 2 || flags.NArg() != 0 || target == "" || digest == "" {
			return errWizardInstallUsage
		}
		return runWizardInstall(ctx, target, digest, stdout)
	}
	if flags.NArg() != 0 || strings.TrimSpace(*site) == "" || strings.IndexFunc(*site, unicode.IsControl) >= 0 || strings.HasPrefix(filepath.ToSlash(*site), "//") {
		return errors.New("wizard requires --site NEW_DIR")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkLocalEnvironment(); err != nil {
		return err
	}
	root, err := filepath.Abs(*site)
	if err != nil {
		return errors.New("invalid site directory")
	}
	parent, err := os.Stat(filepath.Dir(root))
	if err != nil || !parent.IsDir() {
		return errors.New("wizard requires an existing parent directory")
	}
	if _, err = os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		return errors.New("choose a new site directory; existing directories cannot be used")
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	wizard := newSetupWizard(root, parent, listener.Addr().String())
	wizard.personal = personal
	command := portableProgram(runtime.GOOS == "windows") + " setup --interactive"
	if setupInsideProgram(root) {
		if _, err := fmt.Fprintln(stdout, setupLocationNotice+" 可在确认创建前按 Ctrl+C 退出，重新指定目录。"); err != nil {
			return err
		}
	}
	if _, err = fmt.Fprintf(stdout, "新站点目录  %s\n请在本机浏览器中打开完整链接，包含 # 后的校验信息。10 分钟内有效，请勿分享。\nhttp://%s/#%x\n没有可用浏览器时，确认创建前可按 Ctrl+C 退出。在程序目录运行 %s，按提示填写上方目录，路径含空格也无需加引号。\n", root, wizard.host, wizard.key, command); err != nil {
		return err
	}
	if err := wizard.serve(ctx, listener); err != nil {
		return err
	}
	if !wizard.passed {
		_, _ = fmt.Fprintln(stdout, "在程序目录的终端检查已创建的站点。")
		_, _ = fmt.Fprintln(stdout, setupCommand(runtime.GOOS == "windows", "doctor", root))
		return errors.New("站点已创建，但预检未通过。请保留原目录，检查失败项后再启动。")
	}
	if personal {
		return nil
	}
	if _, err = fmt.Fprintln(stdout, "站点已创建并通过预检，服务尚未启动。管理员令牌位于站点 control/.env 中的 TRAP_ADMIN_TOKEN。请勿分享文件或令牌。"); err != nil {
		return err
	}
	return showSetupNext(stdout, root, true)
}

func (wizard *setupWizard) serve(ctx context.Context, listener net.Listener) error {
	server := &http.Server{
		Handler: wizard, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8192,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	if wizard.install != nil {
		// A validated program may need more time to copy, sync and reread on
		// a slow local disk. Installation remains bounded by the session deadline.
		server.WriteTimeout = wizardLifetime
	}
	var err error
	result := make(chan error, 1)
	go func() { result <- server.Serve(listener) }()
	timer := time.NewTimer(time.Until(wizard.expires))
	defer timer.Stop()
	select {
	case err = <-result:
		return err
	case <-wizard.done:
	case <-ctx.Done():
		err = ctx.Err()
	case <-timer.C:
		err = errors.New("wizard expired; run wizard again if the site does not exist")
		if wizard.install != nil {
			err = errors.New("安装链接已过期。请先检查安装目标，必要时用全新目录重试。")
		}
	}
	drain, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if stopErr := server.Shutdown(drain); stopErr != nil {
		_ = server.Close()
		err = errors.Join(err, stopErr)
	}
	if serveErr := <-result; !errors.Is(serveErr, http.ErrServerClosed) {
		err = errors.Join(err, serveErr)
	}
	return err
}

func newSetupWizard(root string, parent os.FileInfo, host string) *setupWizard {
	w := &setupWizard{
		root: root, parent: parent, host: host, expires: time.Now().Add(wizardLifetime),
		done: make(chan struct{}), seen: make(map[string]bool),
	}
	_, _ = rand.Read(w.key[:])
	return w
}

func (w *setupWizard) ServeHTTP(out http.ResponseWriter, r *http.Request) {
	h := out.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("X-Frame-Options", "DENY")
	origin := "http://" + w.host
	if r.Host != w.host || r.URL.IsAbs() || r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.RawPath != "" ||
		len(r.Header.Values("Origin")) > 1 || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != origin) {
		out.WriteHeader(http.StatusForbidden)
		return
	}
	if !time.Now().Before(w.expires) {
		out.WriteHeader(http.StatusGone)
		return
	}
	if w.install == nil && r.URL.Path == "/api/site" || w.install != nil && r.URL.Path == "/api/install" {
		if r.Method != "POST" {
			h.Set("Allow", "POST")
			out.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		fetchSite := r.Header.Get("Sec-Fetch-Site")
		if r.Header.Get("Origin") != origin || (fetchSite != "" && fetchSite != "same-origin") {
			out.WriteHeader(http.StatusForbidden)
			return
		}
		w.action(out, r)
		return
	}
	if r.Method != "GET" {
		h.Set("Allow", "GET")
		out.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var name, mime string
	switch r.URL.Path {
	case "/":
		name, mime = "index.html", "text/html"
		if w.install != nil {
			name = "install.html"
		}
	case "/site.css":
		name, mime = "site.css", "text/css"
	case "/language.js":
		name, mime = "language.js", "text/javascript"
	case "/wizard.js", "/install.js":
		if (r.URL.Path == "/install.js") != (w.install != nil) {
			out.WriteHeader(http.StatusNotFound)
			return
		}
		name, mime = r.URL.Path[1:], "text/javascript"
	default:
		out.WriteHeader(http.StatusNotFound)
		return
	}
	b, err := wizardAssets.ReadFile("wizardweb/" + name)
	if err != nil {
		out.WriteHeader(http.StatusInternalServerError)
		return
	}
	h.Set("Content-Type", mime+"; charset=utf-8")
	if w.personal && name == "index.html" {
		b = bytes.Replace(b, []byte("<html "), []byte("<html data-personal=\"true\" "), 1)
	}
	if runtime.GOOS == "windows" && name == "index.html" {
		b = bytes.Replace(b, []byte("<html "), []byte("<html data-windows=\"true\" "), 1)
	}
	_, _ = out.Write(b)
}

func wizardReply(out http.ResponseWriter, status int, code string) {
	out.Header().Set("Content-Type", "application/json")
	out.WriteHeader(status)
	_ = json.NewEncoder(out).Encode(map[string]string{"status": code})
}

func (w *setupWizard) action(out http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Content-Type") != "application/json" {
		out.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(out, r.Body, 1024))
	if err != nil {
		out.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	proof, err := hex.DecodeString(r.Header.Get("X-Sahara-Proof"))
	mac := hmac.New(sha256.New, w.key[:])
	_, _ = mac.Write(raw)
	if err != nil || !hmac.Equal(proof, mac.Sum(nil)) {
		out.WriteHeader(http.StatusForbidden)
		return
	}
	var req wizardRequest
	// Optional settings require a single explicit boolean under their exact
	// wire names. An older request omitting them keeps the same defaults.
	var fields map[string]json.RawMessage
	if canonical.ValidateUniqueJSONKeys(raw) != nil || json.Unmarshal(raw, &fields) != nil {
		out.WriteHeader(http.StatusBadRequest)
		return
	}
	if w.install != nil {
		w.installAction(out, r, fields)
		return
	}
	for key, value := range fields {
		switch key {
		case "node_id", "action", "nonce", "control_port", "http_port", "ssh_port",
			"enable_mcp", "require_evidence_approval", "sensor_https":
		default:
			out.WriteHeader(http.StatusBadRequest)
			return
		}
		if bytes.Equal(value, []byte("null")) {
			out.WriteHeader(http.StatusBadRequest)
			return
		}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF || (req.Action != "check" && req.Action != "create") {
		out.WriteHeader(http.StatusBadRequest)
		return
	}
	nonce, err := hex.DecodeString(req.Nonce)
	if err != nil || len(nonce) != 16 {
		out.WriteHeader(http.StatusBadRequest)
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.finished || !time.Now().Before(w.expires) || len(w.seen) >= 128 {
		out.WriteHeader(http.StatusGone)
		return
	}
	if w.seen[req.Nonce] {
		out.WriteHeader(http.StatusConflict)
		return
	}
	w.seen[req.Nonce] = true
	site := localSite{Format: localSiteFormat, NodeID: req.Node, Control: req.Control, HTTP: req.HTTP, SSH: req.SSH}
	if !config.ValidNodeID(site.NodeID) {
		wizardReply(out, 422, "node")
		return
	}
	if err := site.validate(); err != nil {
		wizardReply(out, 422, "ports")
		return
	}
	parent, err := os.Stat(filepath.Dir(w.root))
	if err != nil || !os.SameFile(parent, w.parent) {
		wizardReply(out, 409, "directory")
		return
	}
	if _, err = os.Lstat(w.root); !errors.Is(err, os.ErrNotExist) {
		wizardReply(out, 409, "directory")
		return
	}
	if role := wizardBusyRole(site); role != "" {
		wizardReply(out, 409, role)
		return
	}
	if req.Action == "check" {
		wizardReply(out, 200, "checked")
		return
	}

	args := []string{"--site", w.root, "--node-id", site.NodeID, "--control-port", strconv.Itoa(site.Control),
		"--http-port", strconv.Itoa(site.HTTP), "--ssh-port", strconv.Itoa(site.SSH), "--json"}
	if req.RequireApproval {
		args = append(args, "--require-evidence-approval")
	}
	if req.EnableMCP {
		args = append(args, "--enable-mcp")
	}
	if req.SensorHTTPS {
		args = append(args, "--sensor-https")
	}
	if err := runSetup(r.Context(), args, nil, io.Discard, io.Discard); err != nil {
		if _, statErr := os.Lstat(w.root); !errors.Is(statErr, os.ErrNotExist) {
			wizardReply(out, 409, "directory")
			return
		}
		wizardReply(out, 500, "setup")
		return
	}
	// After setup succeeds, no retry can write this site again, even if
	// the client disconnects or the post-creation inspection finds an issue.
	w.finished = true
	defer close(w.done)
	w.passed = runDoctor(r.Context(), []string{"--site", w.root, "--json"}, io.Discard, io.Discard) == nil
	if !w.passed {
		wizardReply(out, 201, "review")
		return
	}
	wizardReply(out, 201, "created")
}

func wizardBusyRole(site localSite) string {
	for _, role := range localRoles {
		listener, err := net.Listen("tcp4", site.address(role))
		if err != nil {
			return role
		}
		defer listener.Close()
	}
	return ""
}
