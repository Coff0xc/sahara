package study

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/world"
)

const (
	localBusinessResponseMax   = 2 << 20
	localBusinessExecutableMax = 256 << 20
)

func businessDigest(value any) string {
	raw, _ := json.Marshal(value) // Only fixed, serializable typed contracts enter here.
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

type localBusinessRun struct {
	ctx         context.Context
	root        string
	program     string
	directory   string
	domain      string
	mode        string
	credentials map[string]world.LedgerCredential
	client      *http.Client
	server      *localBusinessServer
	requests    int
	starts      int
	commands    int
	budget      int
	pin         string
	finalSHA    string
}

func openLocalBusinessRun(ctx context.Context, executable, expectedSHA, prefix, domain, mode string, budget int) (*localBusinessRun, error) {
	root, err := newLocalBusinessDirectory(prefix)
	if err != nil {
		return nil, err
	}
	run := &localBusinessRun{ctx: ctx, root: root, directory: filepath.Join(root, "state"), domain: domain, mode: mode, budget: budget, pin: expectedSHA,
		credentials: map[string]world.LedgerCredential{}}
	run.program, err = stageLocalStudyExecutable(root, executable, expectedSHA)
	if err != nil {
		return run, err // Caller still owns the new private directory.
	}
	run.client = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return run, nil
}

func (live *localBusinessRun) close() (bool, error) {
	var err error
	if live.server != nil {
		err = live.stop()
	}
	if live.client != nil {
		live.client.CloseIdleConnections()
	}
	if live.program != "" {
		digest, _, digestErr := verifyPrivateBusinessFile(live.program, localBusinessExecutableMax)
		live.finalSHA = digest
		if digestErr != nil || digest != live.pin {
			err = errors.Join(err, errors.New("staged executable no longer matches independent pin"))
		}
	}
	if removeErr := os.RemoveAll(live.root); removeErr != nil {
		return false, errors.Join(err, errors.New("remove private synthetic run directory"))
	}
	return true, err
}

func verifyOfflineBusiness[S, E any](live *localBusinessRun, state S, events []E, expected world.LedgerVerification) error {
	credential := filepath.Join(live.root, "actor-auditor.json")
	var verification world.LedgerVerification
	if err := live.invoke(&verification, "world", live.domain, "verify", "--state-dir", live.directory, "--credential", credential); err != nil || verification != expected {
		return errors.New("offline history verification differs from independent event chain")
	}
	var observed S
	if err := live.invoke(&observed, "world", live.domain, "snapshot", "--state-dir", live.directory, "--credential", credential); err != nil || !reflect.DeepEqual(observed, state) {
		return errors.New("offline snapshot differs from independent business state")
	}
	var history []E
	if err := live.invoke(&history, "world", live.domain, "history", "--state-dir", live.directory, "--credential", credential, "--limit", "100"); err != nil || !reflect.DeepEqual(history, events) {
		return errors.New("offline history differs from actual observed business receipts")
	}
	return nil
}

func verifyBusinessSnapshot[S any](live *localBusinessRun, expected S) error {
	var seen S
	if err := live.request("actor-auditor", "/v1/snapshot", nil, http.StatusOK, &seen); err != nil {
		return err
	}
	if !reflect.DeepEqual(seen, expected) {
		return errors.New("actual state differs from independently registered business values")
	}
	return nil
}

func verifyHTTPBusiness[E any](live *localBusinessRun, events []E, expected world.LedgerVerification) (world.LedgerVerification, error) {
	var verification world.LedgerVerification
	if err := live.request("actor-auditor", "/v1/verify", nil, http.StatusOK, &verification); err != nil || verification != expected {
		return world.LedgerVerification{}, errors.New("HTTP verification differs from independent event chain")
	}
	var history []E
	if err := live.request("actor-auditor", "/v1/history?after=0&limit=100", nil, http.StatusOK, &history); err != nil || !reflect.DeepEqual(history, events) {
		return world.LedgerVerification{}, errors.New("HTTP history differs from actual observed receipts")
	}
	return verification, nil
}

func newLocalBusinessDirectory(prefix string) (string, error) {
	parent, err := filepath.Abs(os.TempDir())
	if err != nil || !localBusinessFixedVolume(parent) {
		return "", errors.New("synthetic run requires a local temporary volume")
	}
	root, err := privatefile.MkdirTemp(parent, prefix)
	if err != nil {
		return "", errors.New("create private synthetic run directory")
	}
	if err := privatefile.CheckDirectory(root); err != nil {
		_ = os.Remove(root)
		return "", errors.New("synthetic run directory is not private")
	}
	return root, nil
}

func stageLocalStudyExecutable(root, source, expected string) (string, error) {
	if len(expected) != 64 || strings.ToLower(expected) != expected {
		return "", errors.New("expected lowercase executable SHA-256 is required")
	}
	if _, err := hex.DecodeString(expected); err != nil || !localBusinessFixedVolume(source) {
		return "", errors.New("expected digest and absolute local executable path are required")
	}
	resolved, err := filepath.EvalSymlinks(source)
	if err != nil || !localBusinessFixedVolume(resolved) {
		return "", errors.New("pinned executable does not resolve to a local volume")
	}
	info, err := os.Lstat(source)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > localBusinessExecutableMax {
		return "", errors.New("local executable must be a bounded regular file")
	}
	in, err := os.Open(source)
	if err != nil {
		return "", errors.New("open pinned executable")
	}
	defer in.Close()
	opened, err := in.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return "", errors.New("pinned executable changed during open")
	}
	name := "sahara"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(root, name)
	out, err := privatefile.CreateExclusive(path)
	if err != nil {
		return "", errors.New("create private executable copy")
	}
	hash := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(out, hash), io.LimitReader(in, localBusinessExecutableMax+1))
	if copyErr == nil && runtime.GOOS != "windows" {
		copyErr = out.Chmod(0o700)
	}
	closeErr := errors.Join(out.Sync(), out.Close())
	if copyErr != nil || closeErr != nil || written != info.Size() || written > localBusinessExecutableMax || hex.EncodeToString(hash.Sum(nil)) != expected {
		return "", errors.New("private executable copy does not match expected digest")
	}
	return path, nil
}

func localBusinessDecode(raw []byte, target any) error {
	if len(raw) > localBusinessResponseMax || canonical.ValidateUniqueJSONKeys(raw) != nil {
		return errors.New("invalid bounded business response")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil || decoder.Decode(new(any)) != io.EOF {
		return errors.New("invalid typed business response")
	}
	return nil
}

type boundedLocalOutput struct {
	buffer   bytes.Buffer
	overflow bool
}

func (output *boundedLocalOutput) Len() int { return output.buffer.Len() }

func (output *boundedLocalOutput) Bytes() []byte { return output.buffer.Bytes() }

func (output *boundedLocalOutput) Write(data []byte) (int, error) {
	remaining := localBusinessResponseMax - output.Len()
	if len(data) > remaining {
		output.overflow = true
		_, _ = output.buffer.Write(data[:remaining])
	} else {
		_, _ = output.buffer.Write(data)
	}
	return len(data), nil
}

func (live *localBusinessRun) invokeRaw(args ...string) ([]byte, []byte, int, error) {
	ctx, cancel := context.WithTimeout(live.ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, live.program, args...)
	var stdout, stderr boundedLocalOutput
	cmd.Dir, cmd.Stdout, cmd.Stderr = live.root, &stdout, &stderr
	if err := cmd.Start(); err != nil {
		return nil, nil, 0, errors.New("start pinned local executable")
	}
	live.commands++
	err := cmd.Wait()
	if ctx.Err() != nil || stdout.overflow || stderr.overflow {
		return nil, nil, 0, errors.New("pinned executable timed out, was canceled or exceeded its output bound")
	}
	if err := errors.Join(live.noCredential(stdout.Bytes()), live.noCredential(stderr.Bytes())); err != nil {
		return nil, nil, 0, err
	}
	if err == nil {
		return stdout.Bytes(), stderr.Bytes(), 0, nil
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() <= 0 {
		return nil, nil, 0, errors.New("pinned executable did not exit normally")
	}
	return stdout.Bytes(), stderr.Bytes(), exit.ExitCode(), nil
}

func (live *localBusinessRun) invoke(target any, args ...string) error {
	raw, _, status, err := live.invokeRaw(args...)
	if err != nil {
		return err
	}
	if status != 0 {
		return errors.New("pinned executable business command failed")
	}
	return localBusinessDecode(raw, target)
}

func (live *localBusinessRun) invokeRejected(reason string, args ...string) error {
	stdout, stderr, status, err := live.invokeRaw(args...)
	if err != nil {
		return err
	}
	if status != 1 || len(bytes.TrimSpace(stdout)) != 0 || strings.TrimSpace(string(stderr)) != reason {
		return errors.New("business command did not report the registered rejection")
	}
	return nil
}

func (live *localBusinessRun) write(name string, value any) (string, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return "", errors.New("encode private synthetic input")
	}
	path := filepath.Join(live.root, name)
	if err := privatefile.WriteExclusive(path, raw); err != nil {
		return "", errors.New("write private synthetic input")
	}
	return path, nil
}

func (live *localBusinessRun) provision(spec any, actorIDs []string, target any) error {
	tokens := map[string]string{}
	for _, actor := range actorIDs {
		var raw [32]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return errors.New("generate synthetic role credential")
		}
		token := base64.RawURLEncoding.EncodeToString(raw[:])
		tokens[actor] = token
		credential := world.LedgerCredential{Actor: actor, Token: token}
		live.credentials[actor] = credential
		if _, err := live.write(actor+".json", credential); err != nil {
			return err
		}
	}
	specPath, err := live.write("spec.json", spec)
	if err != nil {
		return err
	}
	tokenPath, err := live.write("tokens.json", tokens)
	if err != nil {
		return err
	}
	return live.invoke(target, "world", live.domain, "init", "--state-dir", live.directory, "--spec", specPath, "--tokens", tokenPath)
}

type localBusinessServer struct {
	cmd     *exec.Cmd
	address string
	cancel  context.CancelFunc
	stdout  *localBusinessServerOutput
	stderr  *boundedLocalOutput
	startup []byte
}

type localBusinessServerOutput struct {
	boundedLocalOutput
	ready chan []byte
	sent  bool
}

func (output *localBusinessServerOutput) Write(data []byte) (int, error) {
	n, err := output.boundedLocalOutput.Write(data)
	if !output.sent {
		if end := bytes.IndexByte(output.Bytes(), '\n'); end >= 0 && end < 4096 {
			output.ready <- bytes.Clone(output.Bytes()[:end+1])
			output.sent = true
		} else if output.Len() >= 4096 {
			output.ready <- nil
			output.sent = true
		}
	}
	return n, err
}

func (live *localBusinessRun) start() error {
	ctx, cancel := context.WithCancel(live.ctx)
	cmd := exec.CommandContext(ctx, live.program, "world", live.domain, "serve", "--state-dir", live.directory, "--bind", "127.0.0.1:0")
	stdout := &localBusinessServerOutput{ready: make(chan []byte, 1)}
	stderr := &boundedLocalOutput{}
	cmd.Dir, cmd.Stdout, cmd.Stderr = live.root, stdout, stderr
	if err := cmd.Start(); err != nil {
		cancel()
		return errors.New("start local business service")
	}
	// One bounded startup document is accepted; all later output remains
	// captured for credential and invariant checks when the process is joined.
	var startup struct {
		Address string `json:"address"`
		Mode    string `json:"mode"`
	}
	var line []byte
	select {
	case line = <-stdout.ready:
	case <-time.After(10 * time.Second):
	case <-ctx.Done():
	}
	decodeErr := localBusinessDecode(line, &startup)
	address, parseErr := netip.ParseAddrPort(startup.Address)
	if decodeErr != nil || parseErr != nil || address.Addr() != netip.MustParseAddr("127.0.0.1") || address.Port() == 0 || startup.Mode != live.mode || live.noCredential(line) != nil {
		cancel()
		_ = cmd.Wait()
		return errors.New("local business service failed readiness or loopback check")
	}
	live.server = &localBusinessServer{cmd: cmd, address: address.String(), cancel: cancel, stdout: stdout, stderr: stderr, startup: line}
	live.starts++
	return nil
}

func (live *localBusinessRun) stop() error {
	server := live.server
	live.server = nil
	if server == nil {
		return nil
	}
	// An abrupt stop exercises durable reopening, not an in-memory reset.
	err := server.cmd.Process.Kill()
	waitErr := server.cmd.Wait()
	server.cancel()
	var exit *exec.ExitError
	if err != nil || !errors.As(waitErr, &exit) {
		return errors.New("local business process did not stop as expected")
	}
	if server.stdout.overflow || server.stderr.overflow || !bytes.Equal(bytes.TrimSpace(server.stdout.Bytes()), bytes.TrimSpace(server.startup)) {
		return errors.New("local business service exceeded or changed its startup response")
	}
	if err := errors.Join(live.noCredential(server.stdout.Bytes()), live.noCredential(server.stderr.Bytes())); err != nil {
		return err
	}
	return nil
}

func (live *localBusinessRun) noCredential(raw []byte) error {
	lower := bytes.ToLower(raw)
	for _, credential := range live.credentials {
		if bytes.Contains(raw, []byte(credential.Token)) {
			return errors.New("business response disclosed a credential")
		}
		if decoded, err := base64.RawURLEncoding.DecodeString(credential.Token); err == nil && len(decoded) == 32 {
			hash := sha256.Sum256(decoded)
			if bytes.Contains(lower, []byte(hex.EncodeToString(hash[:]))) {
				return errors.New("business response disclosed a credential digest")
			}
		}
	}
	return nil
}

func (live *localBusinessRun) request(actor, path string, command any, status int, target any) error {
	if live.server == nil || live.requests >= live.budget {
		return errors.New("local business request requires an active run and remaining budget")
	}
	method, body := http.MethodGet, []byte(nil)
	if command != nil {
		method = http.MethodPost
		var err error
		body, err = json.Marshal(command)
		if err != nil {
			return errors.New("encode registered normal business command")
		}
	}
	request, err := http.NewRequestWithContext(live.ctx, method, "http://"+live.server.address+path, bytes.NewReader(body))
	if err != nil {
		return errors.New("construct local business request")
	}
	credential := live.credentials[actor]
	if credential.Actor != "" {
		request.Header.Set("X-World-Actor", credential.Actor)
		request.Header.Set("Authorization", "Bearer "+credential.Token)
	}
	if command != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	live.requests++
	response, err := live.client.Do(request)
	if err != nil {
		return errors.New("local business HTTP request failed")
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, localBusinessResponseMax+1))
	if err != nil || len(raw) > localBusinessResponseMax || response.StatusCode != status {
		return fmt.Errorf("business HTTP status or response differs (expected %d, observed %d)", status, response.StatusCode)
	}
	if err := live.noCredential(raw); err != nil {
		return err
	}
	if target == nil {
		var refused struct {
			Error string `json:"error"`
		}
		expected := map[int]string{http.StatusUnauthorized: "credential_required", http.StatusForbidden: "permission_denied", http.StatusConflict: "version_or_command_conflict", http.StatusUnprocessableEntity: "business_rule_rejected"}[status]
		if localBusinessDecode(raw, &refused) != nil || expected == "" || refused.Error != expected {
			return errors.New("invalid business rejection response")
		}
		return nil
	}
	return localBusinessDecode(raw, target)
}
