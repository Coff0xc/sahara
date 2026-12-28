package app

import (
	"context"
	"crypto/rand"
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
	"time"

	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

const selfTestPrefix = "sahara-self-test-"

var errSelfCheck = errors.New("isolated site check did not complete")

type selfTestStep struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	State    string `json:"state"`
	Duration int64  `json:"elapsed_ms"`
}

type selfTestReport struct {
	Format        string         `json:"format"`
	Version       string         `json:"version"`
	Schema        int            `json:"control_schema"`
	Platform      string         `json:"platform"`
	Started       time.Time      `json:"started_at"`
	Elapsed       int64          `json:"elapsed_ms"`
	Passed        bool           `json:"passed"`
	Failure       string         `json:"failure,omitempty"`
	Next          string         `json:"next,omitempty"`
	Steps         []selfTestStep `json:"steps"`
	Roles         int            `json:"roles_ready"`
	HTTP          int            `json:"http_status"`
	Events        int            `json:"verified_events"`
	SnapshotFiles int            `json:"snapshot_files"`
	Restored      int            `json:"restored_events"`
	StreamChanged bool           `json:"siem_stream_renewed"`
	Temporary     string         `json:"temporary_state"`
	Saved         bool           `json:"report_saved"`
}

type selfTestProgress struct {
	report selfTestReport
	out    io.Writer
	phase  time.Time
}

var selfTestSteps = map[string][2]string{
	"report":    {"核对报告输出位置", "请使用站点以外私有目录中的全新绝对路径，文件名以 .self-test.json 结尾。"},
	"workspace": {"创建独立私有临时目录", "检查本机临时目录权限、磁盘空间及当前环境，避免在受管站点内运行。"},
	"ports":     {"预留三个随机回环端口", "确认本机允许绑定 IPv4 回环地址后重试。"},
	"setup":     {"创建临时站点并注册测试节点", "检查临时目录权限及磁盘空间，清除外部 AI 日志环境覆盖后重试。"},
	"doctor":    {"停机检查配置和数据库", "检查本机端口冲突、私有目录及数据库支持。"},
	"ready":     {"启动并核验控制中心、HTTP 与 SSH", "检查可执行文件、子进程权限、回环连接与监听限制。"},
	"http":      {"读取一次合成业务状态", "确认本机回环 HTTP 可用，检查是否有进程拦截本机请求。"},
	"stop":      {"按顺序停止三个角色", "检查子进程、文件占用和服务停止时限。"},
	"persist":   {"只读核对事件、密封证据记录和导出序号", "确认本机存储和投递正常，样本须恰好对应一个事件。"},
	"snapshot":  {"生成并核验加密快照", "检查可用临时空间、内存及私有文件权限。"},
	"restore":   {"恢复至独立目录并核对事件和新数据流", "检查存储、文件系统链接能力与临时目录权限。"},
	"cleanup":   {"清理本次创建的临时目录", "临时数据未确认清理。请按本次时间核实独立自检目录，不要清理整个系统临时目录。"},
	"cancelled": {"已取消", "本次自检中止。需要时可重新运行。"},
	"timeout":   {"超过时限", "检查设备负载、磁盘和子进程可用性后再试。"},
}

func (p *selfTestProgress) begin(id string) {
	p.finish(nil)
	p.phase = time.Now()
	label := selfTestSteps[id][0]
	p.report.Steps = append(p.report.Steps, selfTestStep{ID: id, Label: label, State: "running"})
	_, _ = fmt.Fprintf(p.out, "· %s\n", label)
}

func (p *selfTestProgress) finish(err error) {
	n := len(p.report.Steps)
	if n == 0 || p.report.Steps[n-1].State != "running" {
		return
	}
	s := &p.report.Steps[n-1]
	s.Duration = time.Since(p.phase).Milliseconds()
	s.State = "pass"
	if err == nil {
		return
	}
	s.State = "fail"
	id := s.ID
	if errors.Is(err, context.Canceled) {
		id = "cancelled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		id = "timeout"
	}
	if p.report.Failure == "" || s.ID == "cleanup" {
		p.report.Failure = id
		p.report.Next = selfTestSteps[id][1]
	}
}

func runSelfTest(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print only a redacted report on stdout")
	output := fs.String("output", "", "new absolute .self-test.json report outside any site")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: sahara self-test [--json] [--output NEW.self-test.json]")
	}
	program, err := os.Executable()
	if err != nil {
		return errSelfCheck
	}
	return executeSelfTest(ctx, program, *output, *asJSON, stdout)
}

func executeSelfTest(ctx context.Context, program, output string, asJSON bool, stdout io.Writer) error {
	start := time.Now()
	p := &selfTestProgress{out: stdout, report: selfTestReport{
		Format: "sahara-self-test-v1", Version: control.Version, Schema: store.SchemaVersion,
		Platform: runtime.GOOS + "/" + runtime.GOARCH, Started: start.UTC(), Temporary: "not_created",
	}}
	if asJSON {
		p.out = io.Discard
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var reportPath string
	var reportParent os.FileInfo
	if output != "" {
		p.begin("report")
		var err error
		reportPath, err = selfTestOutput(output)
		if err == nil {
			reportParent, err = os.Lstat(filepath.Dir(reportPath))
			if err != nil {
				reportPath = ""
			}
		}
		p.finish(err)
	}
	if p.report.Failure == "" {
		p.begin("workspace")
		room, err := newSelfTestRoom(ctx, os.TempDir())
		if room.path != "" {
			p.report.Temporary = "cleanup_unconfirmed"
		}
		if err == nil {
			err = p.exercise(ctx, room.path, program)
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			p.finish(err)
			p.begin("cleanup")
			err = room.remove()
			if err == nil {
				p.report.Temporary = "removed"
			}
		}
		p.finish(err)
	}
	r := &p.report
	r.Passed = r.Failure == ""
	r.Elapsed = time.Since(start).Milliseconds()
	if reportPath != "" {
		r.Saved = true
		data, err := json.Marshal(r)
		validated, pathErr := selfTestOutput(output)
		current, parentErr := os.Lstat(filepath.Dir(reportPath))
		if err != nil || pathErr != nil || validated != reportPath || parentErr != nil || !os.SameFile(current, reportParent) || privatefile.WriteExclusive(reportPath, append(data, '\n')) != nil {
			r.Saved = false
			r.Passed = false
			if r.Failure == "" {
				r.Failure = "report"
				r.Next = selfTestSteps["report"][1]
			}
		}
	}
	var writeErr error
	if asJSON {
		writeErr = json.NewEncoder(stdout).Encode(r)
	} else if r.Passed {
		_, writeErr = fmt.Fprintf(stdout, "自检通过。三个角色就绪，已核对 1 条合成事件与恢复副本，临时数据已清理。耗时 %d 毫秒。\n", r.Elapsed)
	} else {
		_, writeErr = fmt.Fprintf(stdout, "自检未通过。%s\n%s\n", selfTestSteps[r.Failure][0], r.Next)
	}
	if writeErr != nil {
		return errors.New("cannot write self-test result")
	}
	if !r.Passed {
		return fmt.Errorf("自检失败 [%s]", r.Failure)
	}
	return nil
}

func (p *selfTestProgress) exercise(ctx context.Context, dir, program string) error {
	root := filepath.Join(dir, "site")
	p.begin("ports")
	site, release, err := selfTestPorts(ctx)
	if err != nil {
		return err
	}
	p.begin("setup")
	args := []string{"--site", root, "--node-id", site.NodeID, "--json", "--control-port", strconv.Itoa(site.Control),
		"--http-port", strconv.Itoa(site.HTTP), "--ssh-port", strconv.Itoa(site.SSH)}
	err = runSetup(ctx, args, nil, io.Discard, io.Discard)
	release()
	if err != nil {
		return err
	}
	p.begin("doctor")
	if err := runDoctor(ctx, []string{"--site", root}, io.Discard, io.Discard); err != nil {
		return err
	}
	p.begin("ready")
	sampled := false
	runner := localSupervisor{root: root, executable: program, exercise: func(ctx context.Context) error {
		if err := runSiteStatus(ctx, []string{"--site", root, "--json"}, io.Discard, io.Discard); err != nil {
			return err
		}
		p.report.Roles = len(localRoles)
		p.begin("http")
		status, err := selfTestBusiness(ctx, root, site)
		p.report.HTTP = status
		if err != nil {
			return err
		}
		sampled = true
		p.begin("stop")
		return nil
	}}
	if err := runner.run(ctx, io.Discard); err != nil || !sampled || ctx.Err() != nil {
		return errSelfCheck
	}
	for _, role := range localRoles {
		if roleOwnership(root, role) != "unmanaged_or_stopped" {
			return errSelfCheck
		}
	}
	p.begin("persist")
	original, err := selfTestReadEvent(ctx, root, site)
	if err != nil {
		return err
	}
	p.report.Events = 1
	p.begin("snapshot")
	// The one-use snapshot never leaves the private workspace. Its random
	// passphrase is not written to disk or passed through the command line.
	pass := rand.Text()
	archive := filepath.Join(dir, "exercise.tar.age")
	manifest, err := createSiteSnapshot(ctx, root, archive, pass)
	if err != nil {
		return err
	}
	p.report.SnapshotFiles = len(manifest.Files)
	p.begin("restore")
	dest := filepath.Join(dir, "restored")
	verified, err := checkSiteSnapshot(ctx, archive, dest, pass)
	if err != nil || !manifest.equal(verified) {
		return errSelfCheck
	}
	recovered, err := selfTestReadEvent(ctx, dest, site)
	if err != nil || recovered.id != original.id || recovered.session != original.session || recovered.stream == original.stream {
		return errSelfCheck
	}
	p.report.Restored = 1
	p.report.StreamChanged = true
	return nil
}

func selfTestPorts(ctx context.Context) (localSite, func(), error) {
	site := localSite{Format: localSiteFormat, NodeID: "self-test"}
	var held []net.Listener
	release := func() {
		for _, l := range held {
			_ = l.Close()
		}
	}
	for _, port := range []*int{&site.Control, &site.HTTP, &site.SSH} {
		listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", "127.0.0.1:0")
		if err != nil {
			release()
			return localSite{}, nil, errSelfCheck
		}
		held = append(held, listener)
		*port = listener.Addr().(*net.TCPAddr).Port
	}
	return site, release, nil
}

func selfTestBusiness(ctx context.Context, root string, site localSite) (int, error) {
	return localStatusProbe(ctx, root, site, "Sahara-Local-Self-Test/1")
}

func localStatusProbe(ctx context.Context, root string, site localSite, userAgent string) (int, error) {
	if roleOwnership(root, "sensor") != "held" {
		return 0, errSelfCheck
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16 << 10}
	defer transport.CloseIdleConnections()
	node, err := site.roleConfig(root, "sensor")
	if err != nil {
		return 0, errSelfCheck
	}
	origin, err := site.sensorProbe(transport, node)
	if err != nil {
		return 0, errSelfCheck
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/status", nil)
	if err != nil {
		return 0, errSelfCheck
	}
	req.Header.Set("User-Agent", userAgent)
	// One direct request. RoundTrip never follows redirects or attaches
	// authentication, and the fixed numeric address never needs DNS.
	res, err := transport.RoundTrip(req)
	if err != nil {
		return 0, errSelfCheck
	}
	defer res.Body.Close()
	var sample struct {
		Status      string `json:"status"`
		Environment string `json:"environment"`
	}
	if res.StatusCode != http.StatusOK || !boundedSiteJSON(res.Body, &sample) || sample.Status != "ok" || sample.Environment != "staging" ||
		roleOwnership(root, "sensor") != "held" {
		return res.StatusCode, errSelfCheck
	}
	return res.StatusCode, nil
}

// Compare only local identifiers. Neither the sealed input nor the service
// response, source address, session, event or stream ID enters the report.
type selfTestFact struct{ id, session, stream string }

func selfTestReadEvent(ctx context.Context, root string, site localSite) (selfTestFact, error) {
	var fact selfTestFact
	release, err := stopGuard(root)
	if err != nil {
		return fact, err
	}
	defer release()
	manifest, err := inventorySite(ctx, root)
	if err != nil || requireDelivered(ctx, root, manifest) != nil {
		return fact, errSelfCheck
	}
	db, err := snapshotDatabase(filepath.Join(root, "control", "control.db"))
	if err != nil {
		return fact, err
	}
	defer db.Close()
	err = db.QueryRowContext(ctx, `SELECT e.id,e.session_id,st.uuid FROM events e
JOIN sessions s ON s.id=e.session_id
JOIN requests r ON r.event_id=e.id
JOIN event_evidence ev ON ev.event_id=e.id
JOIN siem_offsets si ON si.kind='interaction' AND si.source_id=e.id
JOIN siem_stream st ON st.id=1
WHERE s.sensor_id=? AND s.transport='http' AND ev.node_id=? AND length(ev.sealed)>0
AND e.method='GET' AND e.target='status' AND e.seq=1 AND si.sequence>0
AND (SELECT COUNT(*) FROM events)=1 AND (SELECT COUNT(*) FROM sessions)=1`, site.NodeID+"-http", site.NodeID).Scan(&fact.id, &fact.session, &fact.stream)
	if err != nil || fact.id == "" || fact.session == "" || fact.stream == "" {
		return selfTestFact{}, errSelfCheck
	}
	return fact, nil
}
