package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/storage"
)

const (
	loginWindows    = "windows-current-user-run"
	loginUnit       = "systemd-user"
	loginRestarts   = 2
	loginUnitPrefix = "[Unit]\nDescription=Sahara local site\n\n[Service]\nType=simple\nUMask=0077\nLimitCORE=0\nNoNewPrivileges=yes\nRestart=no\nKillMode=mixed\nTimeoutStopSec=125s\nExecStart="
	loginUnitSuffix = "\n\n[Install]\nWantedBy=default.target\n"
)

var (
	errLoginUnsupported = errors.New("site-autostart supports Windows current-user sign-in and Linux user systemd only")
	errLoginPath        = errors.New("use a permanent local Sahara executable and private site outside the program directory, without links, control characters, quotes, % or $")
	errLoginScope       = errors.New("use a non-elevated account with a trusted program location and a writable current-user login configuration")
	errLoginConflict    = errors.New("unexpected login entry or owner; nothing will be overwritten, inspect the named item with the current user's OS tools")
	errLoginStale       = errors.New("registration is incomplete or the program or profile changed; review site-autostart remove before enabling again")
	errLoginIO          = errors.New("cannot verify the login configuration; check permissions and run site-autostart status before retrying")
	errLoginLength      = errors.New("login command for Windows exceeds 260 UTF-16 units; use shorter private paths")
	errLoginUsage       = errors.New("usage: sahara site-autostart plan|status|enable|remove --site DIR [--confirm] [--json]")
)

// The backend is confined to one well-known per-user location. Only the
// exact output of loginRegistration may be registered or removed.
type loginEntry struct {
	body   string
	linked bool
}

type loginManager struct {
	kind         string
	read         func(name string) (loginEntry, error)
	change       func(name string, old, next loginEntry) error
	checkProgram func(program, root string) error
}

type loginReport struct {
	Action       string `json:"action"`
	Scope        string `json:"scope"`
	Manager      string `json:"manager"`
	Name         string `json:"name"`
	State        string `json:"registration"`
	Site         string `json:"site"`
	Preflight    bool   `json:"offline_preflight_passed"`
	Preview      bool   `json:"preview"`
	Changed      bool   `json:"changed"`
	RestartLimit int    `json:"role_restart_limit"`
	Notice       string `json:"notice"`
}

func (r loginReport) output(w io.Writer, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(w).Encode(r)
	}
	_, err := fmt.Fprintf(w, "范围  当前用户登录启动 · %s\n登记项  %s\n登记状态  %s    站点  %s\n停机预检通过  %t    仅预览  %t    本次变更  %t\n%s\n", r.Manager, r.Name, r.State, r.Site, r.Preflight, r.Preview, r.Changed, r.Notice)
	return err
}

func loginName(kind, root string) string {
	if kind == loginWindows {
		root = strings.ToLower(root)
	}
	sum := sha256.Sum256([]byte(root))
	name := "Sahara-" + hex.EncodeToString(sum[:12])
	if kind == loginUnit {
		name += ".service"
	}
	return name
}

func safeLoginPath(s string) bool {
	if !utf8.ValidString(s) || s == "" || strings.ContainsAny(s, "\"%$") || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return false
	}
	if !filepath.IsAbs(s) || filepath.Clean(s) != s || filepath.Dir(s) == s || strings.HasPrefix(filepath.ToSlash(s), "//") {
		return false
	}
	for _, component := range strings.Split(filepath.ToSlash(s), "/") {
		if strings.HasSuffix(component, " ") || strings.HasSuffix(component, ".") {
			return false
		}
	}
	return true
}

func loginRegistration(kind, root, program, tag string) (loginEntry, error) {
	if !safeLoginPath(root) || !safeLoginPath(program) || snapshotUnder(root, program) || snapshotUnder(filepath.Dir(program), root) || len(tag) != 32 || strings.ToLower(tag) != tag {
		return loginEntry{}, errLoginPath
	}
	if _, err := hex.DecodeString(tag); err != nil {
		return loginEntry{}, errLoginPath
	}
	if kind == loginUnit {
		program = strings.ReplaceAll(program, `\`, `\\`)
		root = strings.ReplaceAll(root, `\`, `\\`)
	}
	body := fmt.Sprintf(`"%s" site-autostart launch --site "%s" --binding %s`, program, root, tag)
	switch kind {
	case loginWindows:
		if !strings.EqualFold(filepath.Ext(program), ".exe") {
			return loginEntry{}, errLoginPath
		}
		if len(utf16.Encode([]rune(body))) > 260 {
			return loginEntry{}, errLoginLength
		}
	case loginUnit:
		body = loginUnitPrefix + body + loginUnitSuffix
		if len(body) > 16<<10 {
			return loginEntry{}, errLoginPath
		}
	default:
		return loginEntry{}, errLoginUnsupported
	}
	return loginEntry{body: body, linked: true}, nil
}

// Parse only enough to regenerate every byte for the same site. Never
// execute, print, follow, or even open the program from an existing entry.
// Uninstall remains possible after moving a binary or retiring a site.
func ownedLoginEntry(kind, root string, entry loginEntry) bool {
	body := entry.body
	if kind == loginUnit {
		body = strings.TrimSuffix(strings.TrimPrefix(body, loginUnitPrefix), loginUnitSuffix)
	}
	program, tail, ok := strings.Cut(strings.TrimPrefix(body, `"`), `" site-autostart launch --site "`)
	if !ok {
		return false
	}
	if kind == loginUnit {
		program = strings.ReplaceAll(program, `\\`, `\`)
	}
	_, tag, ok := strings.Cut(tail, `" --binding `)
	if !ok {
		return false
	}
	expected, err := loginRegistration(kind, root, program, tag)
	return err == nil && expected.body == entry.body && (entry.linked || kind == loginUnit)
}

// This truncated digest detects changed inputs, not code authenticity.
// Only fixed local files are read. Neither their paths nor individual
// digests are placed in the journal or the login manager.
func boundLoginEntry(kind, root, program, programHash string) (loginEntry, error) {
	h := sha256.New()
	fmt.Fprintf(h, "sahara-login-v1\x00%s\x00%s\x00%s\x00%s", kind, root, program, programHash)
	for _, name := range []string{"site.json", "control/.env", "sensor/.env", "terminal/.env"} {
		data, err := readUpdateFile(filepath.Join(root, name), 64<<10)
		if err != nil {
			return loginEntry{}, errRestartProfile
		}
		sum := sha256.Sum256(data)
		clear(data)
		h.Write(sum[:])
	}
	return loginRegistration(kind, root, program, hex.EncodeToString(h.Sum(nil)[:16]))
}

func runSiteAutostart(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	program, _ := os.Executable()
	return siteAutostart(ctx, args, stdout, stderr, program, platformLoginManager())
}

// Site retirement never changes the user's login manager. A known
// registration must be removed before reactivating a retired site.
func retirementLoginState(m loginManager, root string) string {
	if m.read == nil {
		return "unsupported"
	}
	entry, err := m.read(loginName(m.kind, root))
	if err != nil {
		return "unverified"
	}
	if entry == (loginEntry{}) {
		return "absent"
	}
	if !ownedLoginEntry(m.kind, root, entry) {
		return "conflict"
	}
	if !entry.linked {
		return "incomplete"
	}
	return "registered"
}

func siteAutostart(ctx context.Context, args []string, stdout, stderr io.Writer, program string, m loginManager) error {
	if len(args) == 0 {
		return errLoginUsage
	}
	op := args[0]
	switch op {
	case "plan", "enable", "remove", "status", "launch":
	default:
		return errLoginUsage
	}
	fs := flag.NewFlagSet("site-autostart", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("site", "", "existing local setup site")
	confirm := fs.Bool("confirm", false, "apply enable or remove for this user only")
	asJSON := fs.Bool("json", false, "print a machine-readable registration report")
	binding := fs.String("binding", "", "internal registration binding")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	// Never accept ambiguous targets or a repeated mutation flag.
	if fs.NFlag() == 0 || fs.NArg() != 0 {
		return errLoginUsage
	}
	options := 0
	for _, value := range args[1:] {
		if strings.HasPrefix(value, "-") {
			options++
		}
	}
	if options != fs.NFlag() {
		return errLoginUsage
	}
	if fs.NArg() != 0 || strings.TrimSpace(*path) == "" || strings.HasPrefix(filepath.ToSlash(*path), "//") || (*confirm && op != "enable" && op != "remove") ||
		(*binding != "") != (op == "launch") || op == "launch" && (*asJSON || !filepath.IsAbs(*path)) {
		return errLoginUsage
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.read == nil {
		return errLoginUnsupported
	}
	root, err := filepath.Abs(*path)
	if err != nil || !safeLoginPath(root) {
		return errLoginPath
	}
	// Removal does not need any site secrets or a working installation.
	// A missing directory may still have an exactly matching OS entry.
	siteState := "unknown"
	if resolved, err := storage.CanonicalDirectory(root); err == nil && safeLoginPath(resolved) &&
		(resolved == root || m.kind == loginWindows && strings.EqualFold(resolved, root)) {
		root = resolved
		_, profileErr := readLocalSite(root)
		if marker, err := siteRetirementMarker(root); err == nil && profileErr == nil {
			siteState = "active"
			if marker != "" {
				siteState = "retired"
			}
		}
	}
	name := loginName(m.kind, root)
	report := loginReport{Action: op, Scope: "current_user", Manager: m.kind, Name: name, Site: siteState, State: "unknown", RestartLimit: loginRestarts, Preview: op == "plan" || (op == "remove" || op == "enable") && !*confirm}
	fail := func(cause error) error {
		if op == "launch" {
			return cause
		}
		if errors.Is(cause, errLoginConflict) {
			report.State = "conflict"
		}
		if errors.Is(cause, errLoginIO) {
			report.State = "unknown"
		}
		report.Notice = "未确认可用，请检查当前用户的登记项与站点状态。"
		return errors.Join(cause, report.output(stdout, *asJSON))
	}
	install := op == "plan" || op == "enable"
	if install {
		if siteState == "unknown" {
			return fail(errLoginPath)
		}
		release, err := lockSupervisor(root, true)
		if err != nil {
			return fail(errSiteBusy)
		}
		defer release()
		unlock, err := lockSiteManifest(root, true)
		if err != nil {
			return fail(err)
		}
		defer unlock()
	}
	current, err := m.read(name)
	if err != nil {
		return fail(err)
	}
	report.State = "absent"
	if current != (loginEntry{}) {
		if !ownedLoginEntry(m.kind, root, current) {
			report.State = "conflict"
			return fail(errLoginConflict)
		}
		report.State = "registered"
		if !current.linked {
			report.State = "incomplete"
		}
	}
	if op == "remove" {
		report.Notice = "仅移除当前用户的这一个登记项，保留站点、备份、程序及正在运行的进程。"
		if !*confirm || current == (loginEntry{}) {
			return report.output(stdout, *asJSON)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := m.change(name, current, loginEntry{}); err != nil {
			return fail(err)
		}
		report.Changed = true
		report.State = "absent"
		return report.output(stdout, *asJSON)
	}
	if op == "status" && current == (loginEntry{}) {
		if siteState == "unknown" {
			return fail(errLoginPath)
		}
		report.Notice = "当前用户没有该目录的 Sahara 登录启动登记。"
		return report.output(stdout, *asJSON)
	}
	if siteState == "retired" {
		return fail(errSiteRetired)
	}
	if siteState != "active" || !safeLoginPath(program) {
		return fail(errLoginPath)
	}
	if err := checkLocalEnvironment(); err != nil {
		return fail(err)
	}
	if err := m.checkProgram(program, root); err != nil {
		return fail(err)
	}
	expected := func(hash string) (loginEntry, error) {
		return boundLoginEntry(m.kind, root, program, hash)
	}
	if op == "launch" {
		passed, err := loginRegistration(m.kind, root, program, *binding)
		if err != nil || passed != current || *path != root {
			return errLoginStale
		}
		restart := &restartPolicy{limit: loginRestarts, checkLogin: func(hash string) error {
			wanted, err := expected(hash)
			actual, readErr := m.read(name)
			if err != nil || readErr != nil || wanted != passed || actual != passed {
				return errLoginStale
			}
			return nil
		}}
		runner := localSupervisor{root: root, executable: program, restart: restart}
		return runner.run(ctx, stdout)
	}
	p := &restartPolicy{limit: loginRestarts, preflightOnly: true}
	if install {
		if err := p.prepare(ctx, root, program, io.Discard); err != nil {
			return fail(err)
		}
		report.Preflight = true
	} else if err := p.verifyProgram(ctx, program); err != nil {
		return fail(err)
	}
	wanted, err := expected(p.programHash)
	if err != nil {
		return fail(err)
	}
	if current != (loginEntry{}) && current != wanted {
		if current.linked {
			report.State = "stale"
		}
		return fail(errLoginStale)
	}
	if op == "enable" && *confirm && current == (loginEntry{}) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := m.change(name, current, wanted); err != nil {
			return fail(err)
		}
		report.Changed = true
		report.State = "registered"
	}
	report.Notice = "仅服务当前用户。登录时显示 Sahara 窗口，按 Ctrl+C 可停止。系统可延迟或禁止登录启动。"
	if m.kind == loginUnit {
		report.Notice = "仅服务当前用户。下次 systemd 用户管理器启动时生效，当前会话可手动重新加载。"
	}
	report.Notice += " 登记状态不代表就绪，请用 sahara status 检查。"
	return report.output(stdout, *asJSON)
}
