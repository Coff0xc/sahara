package app

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/store"
)

var errChildProtocol = errors.New("invalid local role supervisor channel")

type localRoleRequest struct {
	Role  string `json:"role"`
	Root  string `json:"site"`
	Nonce string `json:"nonce"`
}

// Internal subprocess only. The parent's private write end is also its
// lifetime signal: cancellation and unexpected parent death both close it.
func runSiteChild(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	pipe, ok := stdin.(*os.File)
	if len(args) != 0 || !ok {
		return errChildProtocol
	}
	if info, err := pipe.Stat(); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		return errChildProtocol
	}
	reader := bufio.NewReaderSize(pipe, 16<<10)
	raw, err := reader.ReadSlice('\n')
	var request localRoleRequest
	if err != nil || json.Unmarshal(raw, &request) != nil || !filepath.IsAbs(request.Root) || len(request.Nonce) < 26 || len(request.Nonce) > 128 {
		return errChildProtocol
	}
	switch request.Role {
	case "control", "sensor", "terminal":
	default:
		return errChildProtocol
	}
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { _, _ = reader.ReadByte(); cancel() }()
	life = context.WithValue(life, siteReadyKey{}, func() error {
		if life.Err() != nil {
			return errChildProtocol
		}
		_, err := io.WriteString(stdout, request.Nonce+"\n")
		return err
	})
	done := make(chan error, 1)
	go func() { done <- serveLocalRole(life, request.Root, request.Role) }()
	select {
	case err := <-done:
		return err
	case <-life.Done():
		select {
		case err := <-done:
			return err
		case <-time.After(28 * time.Second):
			return errors.New("local service shutdown exceeded the time limit")
		}
	}
}

type localChild struct {
	cmd     *exec.Cmd
	role    string
	stop    *os.File
	bound   chan bool
	done    chan struct{}
	started time.Time
	err     error
}

func launchLocalChild(executable, root, role string) (*localChild, error) {
	request := localRoleRequest{Role: role, Root: root, Nonce: rand.Text()}
	message, err := json.Marshal(request)
	if err != nil || len(message) >= 16<<10 {
		return nil, errChildProtocol
	}
	input, stop, err := os.Pipe()
	if err != nil {
		return nil, errChildProtocol
	}
	defer input.Close()
	receipt, output, err := os.Pipe()
	if err != nil {
		stop.Close()
		return nil, errChildProtocol
	}
	defer output.Close()
	cmd := exec.Command(executable, "_site-role")
	cmd.Stdin, cmd.Stdout = input, output
	cmd.Dir = filepath.Join(root, role)
	cmd.Env = []string{}
	for _, key := range []string{"SYSTEMROOT", "WINDIR", "TEMP", "TMP", "TMPDIR"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	configureSiteCommand(cmd)
	child := &localChild{cmd: cmd, role: role, stop: stop, bound: make(chan bool, 1), done: make(chan struct{}), started: time.Now()}
	if err := cmd.Start(); err != nil {
		receipt.Close()
		stop.Close()
		return nil, errors.New("cannot launch local service executable")
	}
	go func() { child.err = cmd.Wait(); close(child.done) }()
	go func() {
		defer receipt.Close()
		expected := request.Nonce + "\n"
		ack := make([]byte, len(expected))
		_, err := io.ReadFull(receipt, ack)
		child.bound <- err == nil && string(ack) == expected
	}()
	if _, err := stop.Write(append(message, '\n')); err != nil {
		_ = stop.Close()
		_ = child.join()
		return nil, errChildProtocol
	}
	return child, nil
}

func (child *localChild) join() error {
	select {
	case <-child.done:
		if child.err != nil {
			return fmt.Errorf("local %s exited abnormally", child.role)
		}
		return nil
	case <-time.After(30 * time.Second):
		// Only this exact process handle is ever signalled. No PID files,
		// process-name searches or pre-existing listeners are involved.
		_ = child.cmd.Process.Kill()
		<-child.done
		return fmt.Errorf("local %s exceeded the graceful stop timeout", child.role)
	}
}

type localSupervisor struct {
	root, executable string
	site             localSite
	sensor           config.Config
	children         []*localChild
	exited           chan string
	restart          *restartPolicy
	// Optional setup step after all child listeners have been confirmed.
	afterStart func(context.Context) error
	// A local acceptance exercise owns the site for exactly one sample.
	// Returning from this hook goes through normal ordered shutdown.
	exercise func(context.Context) error
}

func (v *localSupervisor) close() error {
	var result error
	for _, child := range v.children {
		if child.role != "control" {
			_ = child.stop.Close()
		}
	}
	for i := len(v.children) - 1; i >= 0; i-- {
		child := v.children[i]
		if child.role == "control" {
			_ = child.stop.Close()
		}
		if v.restart != nil && child.role == v.restart.failed {
			// This is precisely the exited process that triggered shutdown.
			// A second abnormal exit or shutdown timeout still blocks restart.
			continue
		}
		result = errors.Join(result, child.join())
	}
	return result
}

func (v *localSupervisor) start(ctx context.Context, role string) (siteRoleStatus, error) {
	empty := siteRoleStatus{}
	if ctx.Err() != nil {
		return empty, ctx.Err()
	}
	child, err := launchLocalChild(v.executable, v.root, role)
	if err != nil {
		return empty, err
	}
	v.children = append(v.children, child)
	exited := v.exited
	go func() { <-child.done; exited <- child.role }()
	startup, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	select {
	case <-startup.Done():
		return empty, fmt.Errorf("%s startup canceled or timed out", role)
	case failed := <-v.exited:
		return empty, fmt.Errorf("local %s stopped during startup", failed)
	case ok := <-child.bound:
		if !ok {
			return empty, fmt.Errorf("local %s did not confirm its listener", role)
		}
	}
	for {
		status := siteStatusFor(startup, v.root, v.site, v.sensor, role, child.started)
		if status.State == "ready" || (status.State == "degraded" && role != "control" && (role == "terminal" || status.Fresh != nil && *status.Fresh)) {
			return status, nil
		}
		select {
		case <-startup.Done():
			return empty, fmt.Errorf("%s readiness check canceled or timed out", role)
		case failed := <-v.exited:
			return empty, fmt.Errorf("local %s stopped during readiness checks", failed)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func runStartSite(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	policy := &restartPolicy{}
	root, err := siteRuntimeFlags("start", args, stderr, nil, policy)
	if err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return errors.New("cannot locate the local Sahara executable")
	}
	runner := localSupervisor{root: root, executable: executable, exited: make(chan string, len(localRoles))}
	if policy.limit > 0 {
		runner.restart = policy
	}
	return runner.run(ctx, stdout)
}

func (v *localSupervisor) run(ctx context.Context, stdout io.Writer) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	release, err := lockSupervisor(v.root, true)
	if err != nil {
		return err
	}
	defer release()
	for {
		if ctx.Err() != nil {
			return nil
		}
		v.children = nil
		v.exited = make(chan string, len(localRoles))
		err := v.runGroup(ctx, stdout)
		if err != nil || v.restart == nil || v.restart.failed == "" || ctx.Err() != nil {
			return err
		}
	}
}

func (v *localSupervisor) runGroup(ctx context.Context, stdout io.Writer) (result error) {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// A running supervisor or manual role already holds a shared lock. Start
	// requires exclusive access for preflight, then holds shared access for
	// the lifetime of this process and each of its children.
	unlock, err := lockSiteManifest(v.root, true)
	if err != nil {
		return err
	}
	// Run offline checks, then confirm each actual kernel bind independently
	// through a private child pipe. A responding address alone proves nothing.
	if v.restart != nil {
		err = v.restart.prepare(ctx, v.root, v.executable, stdout)
	} else {
		report := doctorReport{ControlSchema: store.SchemaVersion, Passed: true}
		report.inspect(ctx, v.root)
		if !report.Passed {
			err = errors.New("cannot start this site; stop all roles and run doctor --site DIR; for an interrupted WAL use site-recover --site DIR")
		}
	}
	unlock()
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return nil
	}
	release, err := holdSiteAccess(v.root, "")
	if err != nil {
		return err
	}
	defer release()
	v.site, err = readLocalSite(v.root)
	if err != nil {
		return err
	}
	v.sensor, err = v.site.roleConfig(v.root, "sensor")
	if err != nil {
		return err
	}
	defer func() {
		result = errors.Join(result, v.close())
		if v.restart != nil {
			result = v.restart.finish(ctx, v.root, result)
		}
	}()
	for _, role := range localRoles {
		status, err := v.start(ctx, role)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		select {
		case role := <-v.exited:
			return fmt.Errorf("local %s stopped before site startup completed", role)
		default:
		}
		label := "就绪"
		if status.State == "degraded" {
			if v.afterStart != nil {
				return fmt.Errorf("%s 尚未就绪，未提交发布，请检查投递队列", role)
			}
			label = "受限，请检查投递队列"
		}
		if _, err := fmt.Fprintf(stdout, "%s  127.0.0.1:%d  %s\n", role, status.Port, label); err != nil {
			return err
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	if v.restart != nil {
		if err := v.restart.ready(v.root); err != nil {
			return err
		}
	}
	if v.exercise != nil {
		return v.exercise(ctx)
	}
	if v.afterStart != nil {
		if err := v.afterStart(ctx); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(stdout, "站点已启动，按 Ctrl+C 停止三个服务。"); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return nil
	case role := <-v.exited:
		if ctx.Err() != nil {
			return nil
		}
		if v.restart != nil {
			v.restart.failed = role
			return v.restart.record(v.root, "unexpected_exit")
		}
		return fmt.Errorf("local %s stopped unexpectedly; stopping the remaining site roles", role)
	}
}
