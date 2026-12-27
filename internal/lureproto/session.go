package lureproto

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privacy"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/sensor"
)

var (
	errMalformed = errors.New("malformed protocol frame")
	errPolicy    = errors.New("interaction unavailable")
	errLimit     = errors.New("command limit reached")
)

type session struct {
	server              *Server
	ctx                 context.Context
	conn                net.Conn
	kind, peer, peerRef string
	commands            int
}

func (s *Server) handle(parent context.Context, kind string, conn net.Conn) {
	deadline := time.Now().Add(s.timeout)
	ctx, cancel := context.WithDeadline(parent, deadline)
	defer cancel()
	host, _, err := net.SplitHostPort(conn.RemoteAddr().String())
	if err != nil || host == "" {
		return
	}
	c := &session{server: s, ctx: ctx, conn: conn, kind: kind, peer: host,
		peerRef: privacy.Digest(s.Runtime.Config.PrivacyKey, host, 24)}
	if err = conn.SetDeadline(deadline); err == nil {
		err = c.run()
	}
	if parent.Err() != nil {
		return
	}
	var ne net.Error
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		c.count(func(p *ProtocolStats) { p.TimedOut++ })
	case err == nil, errors.Is(err, io.EOF):
	case errors.Is(err, errPolicy):
		s.Runtime.Increment("rejected")
		s.Runtime.Traffic.Reject(kind)
		c.count(func(p *ProtocolStats) { p.Rejected++ })
	case errors.Is(err, errLimit):
		s.Runtime.Traffic.Limit(kind)
		c.count(func(p *ProtocolStats) { p.Limited++ })
	case errors.Is(err, errMalformed), errors.Is(err, io.ErrUnexpectedEOF):
		c.count(func(p *ProtocolStats) { p.Malformed++ })
	default:
		c.count(func(p *ProtocolStats) { p.IOErrors++ })
	}
}

func (c *session) count(update func(*ProtocolStats)) {
	c.server.mu.Lock()
	defer c.server.mu.Unlock()
	update(c.server.stats[c.kind])
}

func (c *session) run() error {
	if err := c.allowed(); err != nil {
		return err
	}
	if !c.server.Runtime.Limiter.Allow(c.peerRef) {
		return errPolicy
	}
	switch c.kind {
	case "redis":
		return c.serveRedis()
	case "mysql":
		return c.serveMySQL()
	case "ftp":
		return c.serveFTP()
	case "smtp":
		return c.serveSMTP()
	case "telnet", "status":
		return c.serveStatus(c.kind == "telnet")
	}
	return errMalformed
}

func (c *session) allowed() error {
	if err := c.ctx.Err(); err != nil {
		return err
	}
	runtime := c.server.Runtime
	if runtime.BlockedRef(c.peerRef) {
		runtime.BlockedCount.Add(1)
		return errPolicy
	}
	if runtime.Paused() {
		return errPolicy
	}
	return nil
}

// Check policy after each bounded read. A paused session cannot continue
// using a policy decision that preceded its last (possibly idle) read.
func (c *session) command() error {
	if err := c.allowed(); err != nil {
		return err
	}
	c.commands++
	c.count(func(p *ProtocolStats) { p.Commands++ })
	c.server.Runtime.Increment("commands")
	return nil
}

func (c *session) reply(text string) error {
	_, err := io.WriteString(c.conn, text)
	return err
}

func (c *session) refused() {
	c.count(func(p *ProtocolStats) { p.Refused++ })
}

func (c *session) malformed(err error, message string) error {
	if errors.Is(err, errMalformed) && c.allowed() == nil {
		_ = c.reply(message)
	}
	return err
}

// recordLogin uses only fixed outcomes and IDs from the local scenario.
// Client-supplied names, commands, messages and authentication fields never
// enter the evidence envelope, event summary or logs.
func (c *session) recordLogin(outcome string, match scenario.Match) {
	runtime := c.server.Runtime
	var signals []model.Signal
	if match.ID != "" {
		signals = []model.Signal{model.SignalPlantedCredential}
	}
	sessionKey := privacy.Digest(runtime.Config.PrivacyKey,
		c.kind+":"+c.peer+":"+strconv.FormatInt(time.Now().Unix()/1800, 10), 64)
	observation := runtime.Observation(c.peer, sessionKey, c.kind, "login", signals, "OTHER", "")
	observation.Respond = false
	if match.ID != "" {
		observation.CredentialID, observation.PlacementID = match.ID, match.PlacementID
		observation.CorrelationKey = runtime.CorrelationRef(match.ID)
		observation.KeyScheme = runtime.CorrelationScheme()
	}
	summary := c.kind + " login"
	status, err := runtime.RecordWithStatus(c.ctx, c.peer, observation, summary, summary+" auth="+outcome, nil)
	if err != nil {
		runtime.Increment("errors")
	}
	c.count(func(p *ProtocolStats) {
		switch status {
		case sensor.RecordedAtCenter:
			p.Recorded++
		case sensor.RecordedLocally:
			p.Queued++
		default:
			p.RecordErrors++
		}
	})
}

func (c *session) hostname() string {
	if host := c.server.Runtime.Persona.Hostname; host != "" && !strings.ContainsAny(host, "\r\n\x00") {
		return host
	}
	return "localhost"
}

// ReadSlice has a hard memory bound even if a client never sends LF.
func readLine(reader *bufio.Reader) (string, error) {
	line, err := reader.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) || len(line) > maxLine {
		return "", errMalformed
	}
	if err != nil {
		if len(line) > 0 && errors.Is(err, io.EOF) {
			return "", io.ErrUnexpectedEOF
		}
		return "", err
	}
	if !bytes.HasSuffix(line, []byte("\r\n")) || bytes.ContainsAny(line[:len(line)-2], "\r\x00") {
		return "", errMalformed
	}
	return string(line[:len(line)-2]), nil
}

// Text protocols share framing, accounting and bounded session lifetime.
func (c *session) serveText(banner string, handle func(string, string) (string, bool)) error {
	if err := c.reply(banner); err != nil {
		return err
	}
	reader := bufio.NewReaderSize(c.conn, maxLine)
	for c.commands < maxCommands {
		line, err := readLine(reader)
		if err != nil {
			return c.malformed(err, "500 Invalid command line.\r\n")
		}
		if err = c.command(); err != nil {
			return err
		}
		verb, arg, _ := strings.Cut(line, " ")
		response, done := handle(strings.ToUpper(verb), strings.TrimSpace(arg))
		if response[0] >= '4' {
			c.refused()
		}
		if err = c.allowed(); err != nil {
			return err
		}
		if err = c.reply(response); err != nil || done {
			return err
		}
	}
	return errLimit
}
