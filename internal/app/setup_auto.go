package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/store"
)

type setupAutoResult struct {
	localSite
	Directory string   `json:"directory"`
	Draft     int      `json:"draft"`
	Services  []string `json:"services"`
	Started   bool     `json:"started"`
	Published bool     `json:"published"`
}

func runSetupAuto(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("setup-auto", flag.ContinueOnError)
	flags.SetOutput(stderr)
	id := "lab-" + strings.ToLower(rand.Text())[:12]
	dir := flags.String("site", "sahara-"+id, "new directory in a private local folder outside the program and any site")
	asJSON := flags.Bool("json", false, "print the new site location, ports and draft without secrets")
	start := flags.Bool("start-publish", false, "start this new loopback site and publish after authenticated preflight")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || (*asJSON && *start) || *dir == "" || filepath.Clean(*dir) != *dir || (!filepath.IsAbs(*dir) && !filepath.IsLocal(*dir)) {
		return errors.New("usage: sahara setup-auto [--site NEW_DIR] [--json | --start-publish]")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkLocalEnvironment(); err != nil {
		return err
	}
	root, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	// Hold three distinct OS-assigned loopback ports through provisioning.
	// No role is started and no connections are accepted.
	site, release, err := selfTestPorts(ctx)
	if err != nil {
		return errors.New("cannot reserve three local loopback ports")
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	site.NodeID = id
	if err := site.validate(); err != nil {
		return err
	}
	location := privateDirReport{Action: "create"}
	if code := location.inspect(ctx, root); code != "created" {
		return fmt.Errorf("setup-auto (%s) %s", code, privateDirHints[code])
	}
	result := setupAutoResult{localSite: site, Directory: root, Services: control.InitialSwarmServices()}
	defaults := config.Defaults()
	var admin string
	err = site.provisionWithPlan(ctx, root, false, false, false, defaults.MaxNodes, defaults.SwarmSlots, func(cfg config.Config) error {
		admin = cfg.AdminToken
		card := store.ReleaseCard{Node: site.NodeID, Generation: 1, Language: "auto", X: 64, Y: 64, Services: result.Services}
		return saveInitialDraft(ctx, cfg, card)
	})
	if err != nil {
		return fmt.Errorf("初始化未完成，已保留私有目录 %s，请检查后另选新目录重试。%w", root, err)
	}
	result.Draft = 1
	if *asJSON {
		return json.NewEncoder(stdout).Encode(result)
	}
	if _, err := fmt.Fprintf(stdout, "已建立独立的本机模拟站点 %s\n已注册节点 %s，已保存四层草案（%d 项服务）。尚未启动或发布。\n", root, id, len(result.Services)); err != nil {
		return err
	}
	if *start {
		executable, err := os.Executable()
		if err != nil {
			return err
		}
		release()
		release = nil
		runner := localSupervisor{root: root, executable: executable}
		runner.afterStart = func(ctx context.Context) error {
			return result.publish(ctx, &runner, admin, stdout)
		}
		if err := runner.run(ctx, stdout); err != nil {
			return fmt.Errorf("已请求停止本次启动的服务。保留新站，请先用 doctor 检查，再用 start 打开原站并核对发布记录。%w", err)
		}
		return nil
	}
	if err := showSetupNext(stdout, root, false); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "启动后在本机打开 http://%s，用新站 control/.env 中的管理员令牌登录。等待节点就绪，再到集群页核对预览并确认发布。请勿分享配置。\n", site.address("control"))
	return err
}

// Dispatch in-process through the same administrator and draft checks as the UI.
// No HTTP client, synthetic heartbeat or release is needed for an offline draft.
func saveInitialDraft(ctx context.Context, cfg config.Config, card store.ReleaseCard) (err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	server, err := control.New(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, server.Close()) }()
	body, err := json.Marshal(map[string]any{
		"action": "draft", "confirm": true, "expected": 0, "draft": 0, "cards": []store.ReleaseCard{card},
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, cfg.ControlURL+"/api/v1/swarm", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.RemoteAddr = "127.0.0.1:0"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+cfg.AdminToken)
	resp := httptest.NewRecorder()
	server.Handler.ServeHTTP(resp, req)
	var ack struct {
		Draft int `json:"draft"`
	}
	if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &ack) != nil || ack.Draft != 1 {
		return fmt.Errorf("unable to save initial draft (HTTP %d)", resp.Code)
	}
	return nil
}
