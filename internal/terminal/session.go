package terminal

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/persona"
	"github.com/Coff0xc/sahara/internal/privacy"
	"github.com/Coff0xc/sahara/internal/sensor"

	"golang.org/x/crypto/ssh"
)

type connectionState struct {
	server            *Server
	ctx               context.Context
	raw               net.Conn
	sshConn           *ssh.ServerConn
	peer              string
	username          string
	session           string
	connectionID      string
	suppressLifecycle bool
	tree              *VirtualTree

	started           time.Time
	lastActivity      atomic.Int64
	commands          atomic.Int64
	activeChannels    atomic.Int32
	attempts          int
	lastAuthFailed    atomic.Bool
	handshakeComplete atomic.Bool
	authenticated     atomic.Bool
	authAttempts      atomic.Int32
	authKind          string
	credentialID      string
	placementID       string
	sessionMode       atomic.Value
	jobPolicyVersion  int
	jobSampled        bool
	reasonMu          sync.Mutex
	reason            string

	commandMu sync.Mutex
	orders    *sensor.SimFlowSession // only this connection's channels, under commandMu
	closeOnce sync.Once
}

func (state *connectionState) touch() {
	state.lastActivity.Store(time.Now().UnixNano())
}

func (state *connectionState) close() {
	state.closeOnce.Do(func() {
		if state.raw != nil {
			_ = state.raw.Close()
		}
	})
}

func (state *connectionState) setReason(reason string) {
	state.reasonMu.Lock()
	if state.reason == "" {
		state.reason = reason
	}
	state.reasonMu.Unlock()
}

func (state *connectionState) end(reason string) {
	state.setReason(reason)
	state.close()
}

func (state *connectionState) monitor(done <-chan struct{}) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	idle := time.Duration(state.server.Runtime.Config.SSHIdleSeconds) * time.Second
	lifetime := time.Duration(state.server.Runtime.Config.SSHSessionSeconds) * time.Second
	for {
		select {
		case <-done:
			return
		case now := <-ticker.C:
			last := time.Unix(0, state.lastActivity.Load())
			if now.Sub(last) > idle || now.Sub(state.started) > lifetime {
				state.server.Runtime.Increment("rejected")
				reason := "idle_timeout"
				if now.Sub(state.started) > lifetime {
					reason = "lifetime_timeout"
				}
				state.end(reason)
				return
			}
		}
	}
}

func (state *connectionState) recordFailedAuthentication(ctx context.Context) {
	if state.attempts == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	summary := fmt.Sprintf("SSH authentication failed after %d attempt(s) for %s", state.attempts, safeUsername(state.username))
	observation := state.observation("ssh_login", nil, "")
	_ = state.server.Runtime.Record(ctx, state.peer, observation, summary, "SSH authentication failed", nil)
}

func (state *connectionState) recordLogin(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	signals := []model.Signal{model.SignalUnattributedLogin}
	if state.authKind == authPlanted {
		signals = []model.Signal{model.SignalPlantedCredential}
	}
	observation := state.observation("ssh_login", signals, "")
	if state.authKind == authPlanted && state.credentialID != "" {
		observation.CredentialID, observation.PlacementID = state.credentialID, state.placementID
		observation.CorrelationKey = state.server.Runtime.CorrelationRef(state.credentialID)
		observation.KeyScheme = state.server.Runtime.CorrelationScheme()
	}
	raw := "SSH login user=" + state.username + " auth=" + loginAuthKind(state.authKind)
	if state.authKind == authPlanted && state.placementID != "" {
		raw += " placement=" + state.placementID
	}
	if state.authKind == authPlanted && state.credentialID != "" {
		raw += " credential=" + state.credentialID
	}
	var capture *model.TerminalCapture
	if state.server.Runtime.Config.SSHJobEnabled {
		capture = &model.TerminalCapture{ChannelMode: "login", Action: "login", EntryEligible: state.jobSampled,
			OffsetMS: time.Since(state.started).Milliseconds(), MetadataOnly: true}
	}
	err := state.server.Runtime.Record(ctx, state.peer, observation, "SSH login", raw, capture)
	if err != nil && errors.Is(err, delivery.ErrQueueFull) {
		state.server.Runtime.Increment("errors")
		return err
	}
	if err != nil {
		state.server.Runtime.Increment("errors")
	}
	return nil
}

func (state *connectionState) observation(target model.Target, signals []model.Signal, canary string) model.Observation {
	return state.server.Runtime.Observation(state.peer, sessionDigest(state.server.Runtime.Config.PrivacyKey, state.session),
		"ssh", target, signals, model.Method("SSH"), canary)
}

func (state *connectionState) execute(ctx context.Context, shell *Shell, command, resumeCode string) CommandResult {
	before := time.Now()
	// An accidentally pasted code must never enter a request ID, shell
	// environment, virtual file, command recording or evidence digest.
	if pastedOrderCode.MatchString(command) {
		command = "orderctl invalid"
	}
	cwd := shell.CWD
	target, signals := privacy.SSHIntent(command)
	peerRef := privacy.Digest(state.server.Runtime.Config.PrivacyKey, state.peer, 24)
	var result CommandResult
	fields := strings.Fields(command)
	workflow := state.server.Runtime.Config.SSHJobEnabled
	jobCommand := workflow && len(fields) > 0 && fields[0] == "opsctl"
	orderCommand := len(fields) > 0 && fields[0] == "orderctl"
	orderHandled := false
	action := "command"
	summaryRaw := command
	if orderCommand {
		summaryRaw = "orderctl"
	} else if jobCommand {
		target, signals = privacy.SSHIntent("opsctl")
		summaryRaw = "opsctl"
		if len(fields) > 1 {
			switch fields[1] {
			case "queue", "list", "preview", "submit":
				action = fields[1]
			case "help", "--help":
				action = "help"
			}
		}
	} else if len(fields) == 2 && fields[0] == "cat" && (fields[1] == "/etc/motd" || fields[1] == "/etc/ops-services") {
		action = "directory"
	}

	switch {
	case state.server.Runtime.Blocked(state.peer):
		state.setReason("blocked")
		result = CommandResult{Stderr: "Connection closed.\n", Status: 1, Close: true}
	case state.server.Runtime.Paused():
		state.setReason("paused")
		result = CommandResult{Stderr: "Service temporarily unavailable.\n", Status: 1, Close: true}
	case state.commands.Load() >= maxSSHCommands:
		state.server.Runtime.Increment("rejected")
		result = CommandResult{Stderr: "Command quota reached.\n", Status: 1, Close: true}
	case !state.server.commandLimiter.Allow(peerRef):
		state.server.Runtime.Increment("rejected")
		result = CommandResult{Stderr: "Command rate limit reached.\n", Status: 1, Close: true}
	default:
		state.commandMu.Lock()
		if orderCommand {
			result, orderHandled = state.executeOrder(shell, command, fields, resumeCode, before, signals)
			shell.Status = result.Status
		} else if jobCommand {
			result = state.executeJob(command)
			shell.Status = result.Status
		} else {
			result = shell.Execute(ctx, command)
			if shell.channelMode == "pty" && target == "exit" && result.Close {
				state.setReason("user_exit")
			}
		}
		state.commandMu.Unlock()
	}
	result = result.Bounded()
	state.commands.Add(1)
	state.server.Runtime.Increment("commands")
	state.touch()
	if orderHandled {
		// ApplyChecked already recorded this attempt before committing it.
		return result
	}

	inputRejected := len([]byte(command)) > InputBytes || !utf8.ValidString(command)
	var recording *model.TerminalCapture
	if state.server.Runtime.Config.SSHRecording || workflow {
		recording = &model.TerminalCapture{
			ChannelID:       shell.ChannelID,
			OffsetMS:        time.Since(state.started).Milliseconds(),
			DurationMS:      time.Since(before).Milliseconds(),
			CWD:             cwd,
			Stdin:           command,
			Stdout:          result.Stdout,
			Stderr:          result.Stderr,
			ExitStatus:      result.Status,
			OutputTruncated: result.Truncated,
			InputRejected:   inputRejected,
		}
		if workflow {
			recording.ChannelMode, recording.Action = shell.channelMode, action
			recording.CWD = workflowReference.ReplaceAllString(recording.CWD, "[reference]")
			recording.Stdin = workflowReference.ReplaceAllString(recording.Stdin, "[reference]")
			recording.Stdout = workflowReference.ReplaceAllString(recording.Stdout, "[reference]")
			recording.Stderr = workflowReference.ReplaceAllString(recording.Stderr, "[reference]")
			summaryRaw = workflowReference.ReplaceAllString(summaryRaw, "[reference]")
			recording.EntryEligible = state.jobSampled
			recording.EntryShown = result.Status == 0 && (action == "directory" || action == "help") && strings.Contains(result.Stdout, "opsctl queue")
			recording.Continued = action == "queue" || action == "list" || action == "preview" || action == "submit"
		}
		if jobCommand || orderCommand || !state.server.Runtime.Config.SSHRecording {
			recording.CWD, recording.Stdin, recording.Stdout, recording.Stderr = "", "", "", ""
			recording.MetadataOnly = true
		}
	}
	// A peer closing its channel cancels execution, but its attempted command
	// still needs durable evidence. Keep recording under the server lifetime.
	recordCtx, cancel := context.WithTimeout(state.ctx, 5*time.Second)
	defer cancel()
	observation := state.observation(target, signals, "")
	if recording != nil && recording.EntryShown {
		observation.WorkflowEntry = job.EntryDisplay
	} else if jobCommand && action == "queue" && len(fields) == 2 && result.Status == 127 &&
		!state.jobSampled && state.server.Runtime.JobsActive() {
		observation.WorkflowEntry = job.EntryUnsampled
	}
	err := state.server.Runtime.Record(recordCtx, state.peer, observation, "SSH command", summaryRaw, recording)
	if err != nil {
		state.server.Runtime.Increment("errors")
		if !jobCommand && errors.Is(err, delivery.ErrQueueFull) {
			state.setReason("capture_failed")
			result = CommandResult{Stderr: "Evidence queue unavailable.\n", Status: 1, Close: true}
		}
	}
	return result
}

func (state *connectionState) handleChannel(channel ssh.Channel, requests <-chan *ssh.Request) {
	channelCtx, cancelChannel := context.WithCancel(state.ctx)
	var pty *virtualPTY
	var windows chan chan ptySize
	var snapshot chan ptySize
	queued := 0
	started := false
	var running <-chan CommandResult
	execChannel := false
	defer func() {
		cancelChannel()
		_ = channel.Close()
		// The peer close or transport cancellation also unblocks input. Join
		// the worker before server shutdown releases runtime storage.
		if running != nil {
			<-running
		}
	}()
	for {
		if snapshot != nil && queued == 0 {
			snapshot <- pty.size()
			snapshot = nil
		}
		var request *ssh.Request
		select {
		case snapshot = <-windows:
			// Channel data and requests are delivered separately by the
			// SSH library. Handle requests already buffered at the line
			// boundary. Do not wait for subsequent packets or an ACK.
			queued = len(requests)
			continue
		case result := <-running:
			running = nil
			state.finishChannel(channel, result)
			if execChannel && result.Close {
				state.close()
			}
			return
		case value, ok := <-requests:
			if !ok {
				return
			}
			request = value
			if queued > 0 {
				queued--
			}
		case <-state.ctx.Done():
			state.close()
			return
		}
		state.touch()
		switch request.Type {
		case "pty-req":
			if pty != nil || started {
				_ = request.Reply(false, nil)
				continue
			}
			value, err := parsePTY(request.Payload)
			if err != nil {
				_ = request.Reply(false, nil)
				continue
			}
			pty = value
			_ = request.Reply(true, nil)
		case "window-change":
			_ = request.Reply(pty != nil && pty.resize(request.Payload), nil)
		case "env", "signal":
			_ = request.Reply(false, nil)
		case "shell":
			if started || len(request.Payload) != 0 {
				_ = request.Reply(false, nil)
				continue
			}
			started = true
			state.sessionMode.Store("shell")
			_ = request.Reply(true, nil)
			done := make(chan CommandResult, 1)
			running = done
			if pty != nil {
				windows = make(chan chan ptySize)
			}
			go func() { done <- state.runShell(channelCtx, channel, pty, windows) }()
		case "exec":
			if started || len(request.Payload) > InputBytes+128 {
				_ = request.Reply(false, nil)
				continue
			}
			var execRequest struct{ Command string }
			if err := ssh.Unmarshal(request.Payload, &execRequest); err != nil || len(execRequest.Command) > InputBytes {
				_ = request.Reply(false, nil)
				continue
			}
			started = true
			execChannel = true
			state.sessionMode.Store("exec")
			_ = request.Reply(true, nil)
			done := make(chan CommandResult, 1)
			running = done
			var size ptySize
			if pty != nil {
				size = pty.size()
			}
			go func() {
				shell := NewShell(state.server.Persona, state.tree, state.username, state.fetch)
				shell.channelMode = "exec"
				if pty != nil {
					if err := pty.applyEnvironment(shell, size); err != nil {
						state.server.Runtime.Increment("rejected")
						result := CommandResult{Stderr: "bash: terminal environment limit reached\n", Status: 2}
						_ = writeTerminalResult(channel, pty, result)
						done <- result
						return
					}
				}
				result := state.execute(channelCtx, shell, execRequest.Command, "")
				_ = writeTerminalResult(channel, pty, result)
				done <- result
			}()
		case "subsystem":
			state.server.Runtime.Increment("rejected")
			_ = request.Reply(false, nil)
			if started {
				continue
			}
			state.finishChannel(channel, CommandResult{Status: 127})
			return
		default:
			_ = request.Reply(false, nil)
		}
	}
}

func writeTerminalResult(channel ssh.Channel, pty *virtualPTY, result CommandResult) error {
	if pty != nil {
		if err := pty.write(channel, result.Stdout); err != nil {
			return err
		}
		// Both streams belong to the same virtual terminal when a PTY is used.
		return pty.write(channel, result.Stderr)
	}
	if _, err := io.WriteString(channel, result.Stdout); err != nil {
		return err
	}
	_, err := io.WriteString(channel.Stderr(), result.Stderr)
	return err
}

func (state *connectionState) runShell(ctx context.Context, channel ssh.Channel, pty *virtualPTY, windows chan<- chan ptySize) CommandResult {
	shell := NewShell(state.server.Persona, state.tree, state.username, state.fetch)
	shell.channelMode = "shell"
	if pty != nil {
		shell.channelMode = "pty"
		notice := state.motd()
		shown := pty.write(channel, notice) == nil && strings.Contains(notice, "opsctl queue")
		if state.server.Runtime.Config.SSHJobEnabled {
			capture := &model.TerminalCapture{ChannelID: shell.ChannelID, ChannelMode: "pty", Action: "banner",
				OffsetMS: time.Since(state.started).Milliseconds(), EntryEligible: state.jobSampled, EntryShown: shown, MetadataOnly: true}
			recordCtx, cancel := context.WithTimeout(state.ctx, 5*time.Second)
			defer cancel()
			observation := state.observation("ssh_login", nil, "")
			if shown {
				observation.WorkflowEntry = job.EntryDisplay
			}
			_ = state.server.Runtime.Record(recordCtx, state.peer, observation, "SSH terminal notice", "", capture)
		}
	}
	reader := bufio.NewReaderSize(channel, InputBytes+2)
	size := make(chan ptySize, 1)
	for inputs := 0; inputs < maxSSHCommands && state.commands.Load() < maxSSHCommands; inputs++ {
		if ctx.Err() != nil {
			return CommandResult{Status: 130}
		}
		if pty != nil {
			if err := pty.write(channel, shell.Prompt()); err != nil {
				return CommandResult{Status: 1}
			}
		}
		var command string
		var oversized bool
		var err error
		if pty != nil {
			command, oversized, err = pty.readLine(reader, channel, state.touch)
		} else {
			command, oversized, err = readSSHLine(reader)
		}
		var resumeCode string
		if err == nil && !oversized && state.server.Runtime.SimFlowEnabled() {
			if cmd, _ := parseOrder(command, strings.Fields(command)); cmd.Action == "workspace_open" {
				// Read outside commandMu. The normal pause, block, rate and
				// evidence checks run after input, before any binding changes.
				resumeCode, oversized, err = state.readOrderCode(reader, channel, pty)
			}
		}
		if oversized {
			state.server.Runtime.Increment("rejected")
			result := CommandResult{Stderr: "bash: input limit or encoding rejected\n", Status: 2, Close: true}
			_ = writeTerminalResult(channel, pty, result)
			return result
		}
		if err != nil {
			if errors.Is(err, errTerminalInterrupt) {
				shell.Status = 130
				continue
			}
			if errors.Is(err, io.EOF) {
				return CommandResult{Status: shell.Status}
			}
			return CommandResult{Stderr: "Connection closed.\n", Status: 1, Close: true}
		}
		if pty != nil {
			select {
			case windows <- size:
			case <-ctx.Done():
				return CommandResult{Status: 130}
			}
			select {
			case current := <-size:
				if err := pty.applyEnvironment(shell, current); err != nil {
					state.server.Runtime.Increment("rejected")
					result := CommandResult{Stderr: "bash: terminal environment limit reached\n", Status: 2, Close: true}
					_ = writeTerminalResult(channel, pty, result)
					return result
				}
			case <-ctx.Done():
				return CommandResult{Status: 130}
			}
		}
		result := state.execute(ctx, shell, command, resumeCode)
		if err := writeTerminalResult(channel, pty, result); err != nil {
			if ctx.Err() != nil {
				return CommandResult{Status: 130}
			}
			return CommandResult{Status: 1}
		}
		if result.Close {
			return result
		}
	}
	state.server.Runtime.Increment("rejected")
	result := CommandResult{Stderr: "Command quota reached.\n", Status: 1, Close: true}
	_ = writeTerminalResult(channel, pty, result)
	return result
}

func readSSHLine(reader *bufio.Reader) (string, bool, error) {
	line, err := reader.ReadSlice('\n')
	if len(line) > InputBytes+1 {
		return "", true, nil
	}
	if errors.Is(err, bufio.ErrBufferFull) {
		return "", true, nil
	}
	if err != nil && !(errors.Is(err, io.EOF) && len(line) > 0) {
		return "", false, err
	}
	line = bytesTrimLine(line)
	if !utf8.Valid(line) || len(line) > InputBytes {
		return "", true, nil
	}
	return string(line), false, nil
}

func bytesTrimLine(value []byte) []byte {
	for len(value) > 0 && (value[len(value)-1] == '\n' || value[len(value)-1] == '\r') {
		value = value[:len(value)-1]
	}
	return value
}

func (state *connectionState) finishChannel(channel ssh.Channel, result CommandResult) {
	status := result.Status
	if status < 0 || status > 255 {
		status = 255
	}
	_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(status)}))
	_ = channel.CloseWrite()
}

func safeUsername(value string) string {
	if value == "root" || value == "deploy" {
		return value
	}
	return "[unknown]"
}

var managedLocatorPattern = regexp.MustCompile(`^/lures/[a-f0-9]{32}$`)

func (state *connectionState) fetch(ctx context.Context, args []string) (CommandResult, error) {
	var rawURL string
	force := false
	method := model.Method("GET")
	for _, arg := range args[1:] {
		switch arg {
		case "-f", "--fail":
			force = true
		case "-I", "--head":
			method = "HEAD"
		case "-s", "--silent", "-S", "--show-error":
			continue
		default:
			if strings.HasPrefix(arg, "-") || rawURL != "" {
				return CommandResult{Stderr: "curl: invalid URL arguments\n", Status: 2}, nil
			}
			rawURL = arg
		}
	}
	if rawURL == "" {
		return CommandResult{Stderr: "curl: invalid URL arguments\n", Status: 2}, nil
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "http" || parsed.User != nil || parsed.Fragment != "" ||
		parsed.Hostname() == "" || !validLocalHost(parsed.Hostname(), state.server.Persona) ||
		(parsed.Port() != "" && parsed.Port() != "80" && parsed.Port() != strconv.Itoa(state.server.Runtime.Config.HTTPPort)) {
		return CommandResult{Stderr: "curl: (7) Failed to connect to host\n", Status: 7}, nil
	}
	target, signals, canary := privacy.HTTPIntent(parsed.Path, parsed.RawQuery, "", "", state.server.Persona)
	observation := state.observation(target, signals, canary)
	observation.Method = method
	if managedLocatorPattern.MatchString(parsed.Path) && parsed.RawQuery == "" && parsed.RawPath == "" {
		observation.Target, observation.DecoyLocator = "managed_decoy", parsed.Path
	}
	observation.Respond = true
	summary := string(method) + " " + parsed.Path
	sealed, err := evidence.Capture(state.server.Runtime.Config.EvidenceKey, state.peer, observation.Transport, summary,
		string(method)+" "+parsed.RequestURI()+"\n", observation.EventID, observation.SensorID, nil)
	if err != nil {
		return CommandResult{Stderr: "curl: (7) Failed to connect to host\n", Status: 7}, err
	}
	observation.Evidence = sealed
	reply, err := state.server.Runtime.Deliver(ctx, observation)
	if err != nil {
		return CommandResult{Stderr: "curl: (7) Failed to connect to host\n", Status: 7}, err
	}
	body := reply.Body
	if method == "HEAD" {
		body = ""
	}
	if body != "" && !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	status := 0
	if force && reply.Status >= 400 {
		status = 22
	}
	return CommandResult{Stdout: body, Status: status}, nil
}

// fetchScenarioRoute serves a declared downstream node and records the actual
// connectivity event. An undeclared host never reaches this function.
func (state *connectionState) fetchScenarioRoute(ctx context.Context, parsed *url.URL, route sensor.ScenarioRoute, method model.Method) (CommandResult, error) {
	if parsed.Port() != "" && parsed.Port() != strconv.Itoa(route.Port) {
		return CommandResult{Stderr: "curl: (7) Failed to connect to host\n", Status: 7}, nil
	}
	body, found := route.Files[parsed.Path]
	if !found {
		body = "not found\n"
	}
	if route.Files[parsed.Path] != "" && !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	observation := state.observation("config", nil, "")
	observation.Method = method
	observation.Respond = true
	summary := string(method) + " " + parsed.Path + " route=" + route.Role
	if err := state.server.Runtime.Record(ctx, state.peer, observation, summary,
		summary+"\n", nil); err != nil {
		return CommandResult{Stderr: "curl: (7) Failed to connect to host\n", Status: 7}, nil
	}
	if !found {
		return CommandResult{Stdout: "404 not found\n", Status: 22}, nil
	}
	if method == "HEAD" {
		return CommandResult{}, nil
	}
	return CommandResult{Stdout: body}, nil
}

func validLocalHost(host string, scene persona.Persona) bool {
	return host == "localhost" || host == "127.0.0.1" || strings.EqualFold(host, scene.Hostname)
}
