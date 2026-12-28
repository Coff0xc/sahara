package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
)

// This check is deliberately offline. It does not read ambient credentials,
// initialize a registry or open the control database with a writer.
func runOperatorOIDCCheck(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	usage := errors.New("operator oidc-check --state-dir ABS_DIR [--oidc-file ABS.oidc.json] checks a stopped standalone HTTPS control using its private .env")
	fs := flag.NewFlagSet("operator oidc-check", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var state, candidate string
	fs.Func("state-dir", "stopped standalone center", func(raw string) error {
		if state != "" || !filepath.IsAbs(raw) {
			return usage
		}
		state = raw
		return nil
	})
	fs.Func("oidc-file", "alternate private *.oidc.json for this check only", func(raw string) error {
		if candidate != "" || !filepath.IsAbs(raw) || filepath.Clean(raw) != raw {
			return usage
		}
		candidate = raw
		return nil
	})
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		_, err := fmt.Fprintln(stderr, usage.Error())
		return err
	} else if err != nil || fs.NArg() != 0 || state == "" {
		return usage
	}
	root, err := storage.CanonicalDirectory(state)
	if err != nil || privatefile.CheckDirectory(root) != nil {
		return usage
	}
	done, err := controlProfileLease(root, true)
	if err != nil {
		return errors.New("请先停止独立控制中心，再核对私有 .env 及目录权限")
	}
	defer done()
	cfg, err := config.LoadDirectory(root)
	if candidate != "" {
		cfg.OperatorOIDCFile = candidate
	}
	if err != nil || cfg.RequireSecrets("control") != nil || cfg.OperatorOIDCFile == "" ||
		!filepath.IsAbs(cfg.ControlTLSCert) || !filepath.IsAbs(cfg.ControlTLSKey) {
		return errors.New("请核对独立控制中心 .env、OIDC 设置、TLS 证书与私钥的绝对路径")
	}
	path := filepath.Join(root, "control.db")
	registry := filepath.Join(root, "operators.db")
	quiet := func() bool { return standaloneQuiet(path) && standaloneQuiet(registry) }
	if _, err := privatefile.StatRegular(path); err != nil || !quiet() {
		return errors.New("请确认控制库和操作员库均已正常关闭，切勿手动删除日志文件")
	}
	if _, err := os.Lstat(registry); !errors.Is(err, os.ErrNotExist) && !rollbackRegistry(registry) {
		return errors.New("操作员库格式或权限无法验证")
	}
	db, err := snapshotDatabase(path)
	if err != nil {
		return errors.New("无法只读打开控制库")
	}
	defer db.Close()
	var version int
	if db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version) != nil || version != store.SchemaVersion {
		return errors.New("控制库版本不匹配，请先完成离线迁移")
	}
	check, checked := control.CheckOperatorLogin(ctx, cfg, db)
	if !quiet() {
		return errors.New("检查时有其他程序打开数据库，请停机后重试")
	}
	report := struct {
		control.OperatorCheck
		Candidate bool `json:"candidate"`
	}{check, candidate != ""}
	if err := json.NewEncoder(stdout).Encode(report); err != nil {
		return err
	}
	return checked
}
