package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

type privateDirReport struct {
	Format  string `json:"format"`
	Action  string `json:"action"`
	OK      bool   `json:"ok"`
	Created bool   `json:"created"`
	Code    string `json:"code"`
	Message string `json:"message"`
	FreeMiB *int64 `json:"free_mib,omitempty"`
}

var privateDirHints = map[string]string{
	"usage":          "请使用 private-dir check --dir 绝对路径 或 private-dir create --dir 新目录绝对路径，可追加 --json。",
	"path":           "请指定完整的本机绝对路径。使用原始目录名，去掉末尾分隔符、点号路径段和通配符。",
	"reserved":       "请选择个人主目录下独立的新子目录，避开系统、程序、登录配置、站点和密钥管理目录。",
	"managed":        "该位置属于现有站点、节点或受管数据。请在这些目录之外单独准备备份位置。",
	"missing_parent": "父目录不存在。请指定已有的个人目录，每次只新建一层。",
	"missing":        "要检查的目录不存在。确认上级目录后，可用 private-dir create 明确新建。",
	"exists":         "目标已有同名目录或文件。可用 private-dir check 检查已有目录，或另选新名称。",
	"link":           "路径中含链接、重定向或别名。请直接选择本机目录的原始路径。",
	"not_directory":  "路径中包含普通文件或其他非目录对象。请另选已有目录。",
	"volume":         "请使用可确认支持本机权限、可写的本地磁盘，避开网络卷、共享挂载和只读卷。",
	"parent":         "父目录未通过所有权或写入权限检查。请用个人账号在自己管理的本地目录下操作。",
	"permissions":    "该目录没有通过私有权限检查。请另选新名称用 private-dir create 创建，不要更改共享目录的权限。",
	"access":         "无法确认目录读写权限或检查其上级目录。请在自己可读写的个人目录下重试。",
	"space":          "磁盘已满或无法读取可用容量。请选用有足够空间的本地磁盘。",
	"changed":        "检查期间目录发生变化。请停止其他操作，重新核对后再试。",
	"cancelled":      "操作已取消。请重新检查目标位置。",
	"created":        "已创建并复核空私有目录。请将备份、密钥和报告分别存放，写入时使用全新文件名。",
	"checked":        "已通过本机目录和权限检查。未试写文件，未核验目录内已有文件的权限或内容。",
}

// Parse only the documented flags. Never reflect a supplied path or an
// unrecognized argument in diagnostics, including malformed JSON requests.
func runPrivateDir(ctx context.Context, args []string, stdout, _ io.Writer) error {
	r := privateDirReport{Format: "sahara-private-dir-v1", Action: "invalid", Code: "usage"}
	asJSON := slices.Contains(args, "--json")
	if len(args) > 0 && (args[0] == "check" || args[0] == "create") {
		r.Action = args[0]
		path, ok := privateDirArgs(args[1:])
		if ok {
			r.Code = r.inspect(ctx, path)
		}
	}
	r.OK = r.Code == "created" || r.Code == "checked"
	r.Message = privateDirHints[r.Code]
	if !r.OK && r.Created {
		r.Message = "已创建目录，但未通过复核。已保留现场，请勿写入。" + r.Message
	}
	if asJSON {
		if err := json.NewEncoder(stdout).Encode(r); err != nil {
			return err
		}
	} else if _, err := fmt.Fprintln(stdout, r.Message); err != nil {
		return err
	}
	if !r.OK {
		return errors.New("私有目录操作未通过")
	}
	return nil
}

func privateDirArgs(args []string) (string, bool) {
	var dir string
	var seen, jsonFlag bool
	for len(args) > 0 {
		a := args[0]
		args = args[1:]
		switch {
		case a == "--json" && !jsonFlag:
			jsonFlag = true
		case a == "--dir" && !seen && len(args) > 0:
			dir, args, seen = args[0], args[1:], true
		case strings.HasPrefix(a, "--dir=") && !seen:
			dir, seen = strings.TrimPrefix(a, "--dir="), true
		default:
			return "", false
		}
	}
	return dir, seen && dir != ""
}

func privateDirLocation(path string) string {
	if !utf8.ValidString(path) || strings.IndexFunc(path, unicode.IsControl) >= 0 ||
		!filepath.IsAbs(path) || filepath.Clean(path) != path || strings.HasPrefix(filepath.ToSlash(path), "//") ||
		path == filepath.Dir(path) || filepath.Dir(path) == filepath.Dir(filepath.Dir(path)) {
		return "path"
	}
	for dir := path; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		name := filepath.Base(dir)
		// The same device name with an extension can be accepted by one
		// Windows release and rejected by another. Require a portable stem.
		stem, _, _ := strings.Cut(name, ".")
		stem = strings.TrimRight(stem, " ")
		if !filepath.IsLocal(name) || stem != "" && !filepath.IsLocal(stem) ||
			strings.TrimRight(name, " .") != name || strings.ContainsAny(name, `\/:*?"<>|`) {
			return "path"
		}
		switch strings.ToLower(name) {
		case ".ssh", ".gnupg", ".aws", ".kube", ".azure", ".docker", ".git", ".env", "service-accounts", "startup", "launchagents":
			return "reserved"
		}
	}
	switch strings.ToLower(filepath.Base(path)) {
	case "site.json", fleetNodeManifest, fleetAdminManifest, "role.lock", restartFile, historyName, installReceiptName(1):
		return "reserved"
	}
	if !localSelfTestVolume(path) {
		return "volume"
	}
	home, _ := os.UserHomeDir()
	config, _ := os.UserConfigDir()
	cache, _ := os.UserCacheDir()
	for _, own := range []string{home, config, cache, os.TempDir(), os.Getenv("LOCALAPPDATA")} {
		if own != "" && strings.EqualFold(filepath.Clean(own), path) {
			return "reserved"
		}
	}
	program, err := os.Executable()
	if err != nil || snapshotUnder(filepath.Dir(program), path) || privateDirSystemPath(path) {
		return "reserved"
	}
	if site, err := personalSitePath(); err == nil && snapshotUnder(site, path) {
		return "managed"
	}
	return ""
}

// Walk from the root down. In particular do not follow a link in order to
// look for a site marker, even when it points back to a private directory.
func inspectPrivateDirChain(path string, parent bool) (os.FileInfo, string) {
	var chain []string
	for dir := path; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		chain = append(chain, dir)
	}
	var last os.FileInfo
	for i := len(chain) - 1; i >= 0; i-- {
		dir := chain[i]
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			if parent || i > 0 {
				return nil, "missing_parent"
			}
			return nil, "missing"
		}
		if err != nil {
			return nil, "access"
		}
		if info.Mode()&os.ModeSymlink != 0 || privateDirRedirected(dir) {
			return nil, "link"
		}
		if !info.IsDir() {
			return nil, "not_directory"
		}
		last = info
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || !strings.EqualFold(resolved, path) {
		return nil, "link"
	}
	if !privateDirVolume(path) {
		return nil, "volume"
	}
	if !parent && privatefile.CheckDirectory(path) != nil {
		return nil, "permissions"
	}
	if !privateDirAccess(path, last, parent) {
		if parent {
			return nil, "parent"
		}
		return nil, "access"
	}
	if !separateUpdateRoot(filepath.Join(path, "output")) {
		return nil, "managed"
	}
	for _, dir := range chain {
		for _, name := range []string{fleetNodeManifest, fleetAdminManifest, "role.lock", restartFile} {
			if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
				return nil, "managed"
			}
		}
	}
	return last, ""
}

func (r *privateDirReport) inspect(ctx context.Context, path string) string {
	if reason := privateDirLocation(path); reason != "" {
		return reason
	}
	if ctx.Err() != nil {
		return "cancelled"
	}
	if r.Action == "create" {
		parent, name := filepath.Dir(path), filepath.Base(path)
		info, reason := inspectPrivateDirChain(parent, true)
		if reason != "" {
			return reason
		}
		root, err := os.OpenRoot(parent)
		if err != nil {
			return "access"
		}
		defer root.Close()
		if current, err := root.Stat("."); err != nil || !os.SameFile(info, current) {
			return "changed"
		}
		if _, err := root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			if err == nil {
				return "exists"
			}
			return "access"
		}
		if free, err := storage.Available(parent); err != nil || free == 0 {
			return "space"
		}
		if ctx.Err() != nil {
			return "cancelled"
		}
		if err := makePrivateDir(root, path); err != nil {
			if errors.Is(err, os.ErrExist) {
				return "exists"
			}
			return "access"
		}
		r.Created = true
		actual, err := root.Lstat(name)
		current, statErr := os.Lstat(path)
		if err != nil || statErr != nil || !os.SameFile(actual, current) {
			return "changed"
		}
	}
	info, reason := inspectPrivateDirChain(path, false)
	if reason != "" {
		return reason
	}
	canonical, err := storage.CanonicalDirectory(path)
	if err != nil || !strings.EqualFold(path, canonical) {
		return "changed"
	}
	if ctx.Err() != nil {
		return "cancelled"
	}
	if r.Created {
		d, err := os.Open(path)
		if err != nil {
			return "access"
		}
		defer d.Close()
		if pinned, err := d.Stat(); err != nil || !os.SameFile(info, pinned) {
			return "changed"
		}
		if _, err := d.ReadDir(1); !errors.Is(err, io.EOF) {
			return "changed"
		}
	}
	free, err := storage.Available(path)
	if err != nil || free == 0 {
		return "space"
	}
	mib := free >> 20
	r.FreeMiB = &mib
	if r.Created {
		return "created"
	}
	return "checked"
}
