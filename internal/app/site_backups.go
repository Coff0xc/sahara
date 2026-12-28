package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"
)

const (
	siteBackupsUsage        = "sahara site-backups (--personal | --directory ABS_DIR ...) [--check list|decrypt|full] [--key-dir ABS_DIR | --key ABS_FILE.key] [--sha256 HEX ...] [--max-age 168h] [--json]"
	maxCatalogDirs          = 8
	maxCatalogEntries       = 1024
	maxCatalogFiles         = 64
	maxCatalogBytes   int64 = 32 << 30
	maxCatalogOne     int64 = 8 << 30
)

var (
	errCatalogArgs   = errors.New("请核对检查层级、互相独立的绝对目录、密钥来源和摘要。用 site-backups --help 查看用法")
	errCatalogReview = errors.New("备份清单存在待核对项。请保留原件，按目录和项目编号复核")
	errCatalogOutput = errors.New("无法完整写出备份清单，请重新检查")
)

type catalogOptions struct {
	roots           []string
	personal, json  bool
	mode, key, keys string
	age             time.Duration
	digests         map[string]int
}

func parseCatalogOptions(args []string) (catalogOptions, error) {
	o := catalogOptions{digests: map[string]int{}}
	fs := flag.NewFlagSet("site-backups", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	for name, dst := range map[string]*bool{"json": &o.json, "personal": &o.personal} {
		fs.BoolFunc(name, "", func(v string) error {
			if *dst || v != "true" {
				return errCatalogArgs
			}
			*dst = true
			return nil
		})
	}
	var maxAge string
	for name, dst := range map[string]*string{"check": &o.mode, "key": &o.key, "key-dir": &o.keys, "max-age": &maxAge} {
		fs.Func(name, "", func(v string) error {
			if *dst != "" || v == "" {
				return errCatalogArgs
			}
			*dst = v
			return nil
		})
	}
	fs.Func("directory", "", func(v string) error {
		if len(o.roots) >= maxCatalogDirs || v == "" {
			return errCatalogArgs
		}
		o.roots = append(o.roots, v)
		return nil
	})
	fs.Func("sha256", "", func(v string) error {
		v = strings.ToLower(v)
		if !proofDigest(v) || o.digests[v] != 0 || len(o.digests) >= maxCatalogFiles {
			return errCatalogArgs
		}
		o.digests[v] = len(o.digests) + 1
		return nil
	})
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if fs.NArg() != 0 || o.personal && len(o.roots) > 0 || !o.personal && len(o.roots) == 0 || o.key != "" && o.keys != "" {
		return o, errCatalogArgs
	}
	if o.personal {
		o.roots = []string{backupSuggestedDir("Backups")}
	}
	switch o.mode {
	case "", "list":
		o.mode = "list"
		if o.keys != "" || o.key != "" || maxAge != "" {
			return o, errCatalogArgs
		}
	case "decrypt", "full":
		if o.key != "" {
			if !catalogKeyName(o.key) || !catalogAbs(o.key) {
				return o, errCatalogArgs
			}
			o.keys = filepath.Dir(o.key)
		} else if o.keys == "" {
			if !o.personal {
				return o, errCatalogArgs
			}
			o.keys = backupSuggestedDir("Keys")
		}
		if !catalogAbs(o.keys) {
			return o, errCatalogArgs
		}
		o.age = 7 * 24 * time.Hour
		if maxAge != "" {
			d, err := time.ParseDuration(maxAge)
			if err != nil || d < time.Second || d > 365*24*time.Hour || d%time.Second != 0 {
				return o, errCatalogArgs
			}
			o.age = d
		}
	default:
		return o, errCatalogArgs
	}
	for _, p := range o.roots {
		if !catalogAbs(p) {
			return o, errCatalogArgs
		}
	}
	// Reject overlapping roots lexically before consulting the filesystem.
	// Identity checks on the validated roots follow during discovery.
	dirs := append([]string{o.keys}, o.roots...)
	for i, p := range dirs {
		if p == "" {
			continue
		}
		for _, q := range dirs[:i] {
			if q != "" && (snapshotUnder(p, q) || snapshotUnder(q, p) || strings.EqualFold(p, q)) {
				return o, errCatalogArgs
			}
		}
	}
	return o, nil
}

func catalogAbs(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && path != filepath.Dir(path) && !strings.HasPrefix(filepath.ToSlash(path), "//")
}

func catalogKeyName(path string) bool {
	return strings.HasSuffix(path, ".key") && !strings.HasSuffix(strings.ToLower(path), ".access.key") && len(filepath.Base(path)) > len(".key")
}

func runSiteBackups(ctx context.Context, args []string, out, diag io.Writer) error {
	o, err := parseCatalogOptions(args)
	if errors.Is(err, flag.ErrHelp) {
		_, err = fmt.Fprintln(out, siteBackupsUsage+`
默认 list 只清点密文。decrypt 解密到流末尾并核对清单。full 在私有临时目录独立核对整站。
--personal 使用向导建议的归档目录，解密时默认按同名前缀从建议密钥目录匹配。
--directory 可重复指定 1 至 8 个独立私有目录。解密需另选 --key-dir 或明确的共用 --key。
--sha256 可重复输入独立保存的密文摘要，只解密匹配项。摘要匹配不能证明签名或最新授权。
--max-age 仅用于 decrypt 或 full，默认 168h，允许 1s 至 8760h 的整秒时长。
清单不验证当前授权，恢复前须独立核对最新撤销、轮换和签收记录。
每目录最多 1024 项，仅检查第一层 .tar.age。总计最多 64 份、32 GiB，每份最多 8 GiB。`)
		return err
	}
	if err != nil {
		return errCatalogArgs
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	progress := io.Discard
	if !o.json && o.mode != "list" {
		progress = diag
	}
	report, err := scanSiteBackups(ctx, o, progress)
	if err != nil {
		return err
	}
	if o.json {
		err = json.NewEncoder(out).Encode(report)
	} else {
		err = report.write(out)
	}
	if err != nil {
		return errCatalogOutput
	}
	if report.Status != "ok" {
		return errCatalogReview
	}
	return nil
}

// Only these fields can reach either renderer. Directory and file
// references are ordinal within this invocation. The digest covers ciphertext.
type catalogReport struct {
	Format         string             `json:"format"`
	Check          string             `json:"check"`
	Status         string             `json:"status"`
	Evaluated      time.Time          `json:"evaluated_at"`
	AgeSeconds     int64              `json:"max_age_seconds,omitempty"`
	Digests        int                `json:"requested_digests"`
	Missing        int                `json:"missing_digests"`
	MissingRefs    []int              `json:"missing_digest_numbers,omitempty"`
	Failed         int                `json:"failed_items"`
	Excluded       int                `json:"excluded_items"`
	Decrypted      int                `json:"decrypted_items"`
	Verified       int                `json:"fully_verified_items"`
	Expired        int                `json:"older_than_limit"`
	CleanupUnknown bool               `json:"temporary_cleanup_unconfirmed"`
	Signature      bool               `json:"signature_verified"`
	Current        bool               `json:"current_access_verified"`
	Release        bool               `json:"release_authorized"`
	Dirs           []catalogDirectory `json:"directories"`
	Items          []catalogItem      `json:"items"`
	Groups         []catalogGroup     `json:"source_groups"`
}

type catalogDirectory struct {
	Ref        string `json:"ref"`
	Status     string `json:"status"`
	Candidates int    `json:"candidates"`
}
type catalogItem struct {
	Ref        string     `json:"ref"`
	Status     string     `json:"status"`
	Size       int64      `json:"ciphertext_bytes,omitempty"`
	Digest     string     `json:"archive_sha256,omitempty"`
	Match      string     `json:"digest_check"`
	Record     int        `json:"digest_number,omitempty"`
	SameAs     string     `json:"same_ciphertext_as,omitempty"`
	Decryption string     `json:"decryption"`
	Site       string     `json:"site_check"`
	Schema     int        `json:"control_schema,omitempty"`
	Created    *time.Time `json:"backup_at,omitempty"`
	Freshness  string     `json:"freshness"`
	Group      string     `json:"source_group,omitempty"`
}
type catalogGroup struct {
	Ref     string `json:"ref"`
	Latest  string `json:"latest_verified"`
	Current string `json:"latest_current_within_age,omitempty"`
}
