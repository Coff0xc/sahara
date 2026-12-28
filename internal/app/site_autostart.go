package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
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
	errLoginLength      = errors.New("Windows login command exceeds 260 UTF-16 units; use shorter private paths")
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
