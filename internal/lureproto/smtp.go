package lureproto

import (
	"bytes"
	"strings"

	"github.com/Coff0xc/sahara/internal/scenario"
)

func (c *session) serveSMTP() error {
	host := c.hostname()
	if err := c.reply("220 " + host + " ESMTP\r\n"); err != nil {
		return err
	}
	upgrade, err := c.smtpStage(host, false)
	if err != nil || !upgrade {
		return err
	}
	conn, err := c.smtpHandshake()
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := c.allowed(); err != nil {
		return err
	}
	// RFC 3207 section 4.2: forget the greeting and start a fresh parser.
	// Keep the original deadline, connection slot and request budget.
	c.conn = conn
	_, err = c.smtpStage(host, true)
	return err
}

func (c *session) smtpStage(host string, encrypted bool) (bool, error) {
	greeted, extended, upgrade := false, false, false
	authRefused := false
	enabled := c.server.smtpTLS != nil
	err := c.textStage(readFrameLine, func(line []byte, buffered bool) (string, bool) {
		name, arg, hasArg := bytes.Cut(line, []byte(" "))
		if len(name) > len("STARTTLS") {
			return "502 Command not implemented.\r\n", false
		}
		verb := strings.ToUpper(string(name))
		switch verb {
		case "EHLO", "HELO":
			if len(bytes.TrimSpace(arg)) == 0 {
				return "501 Domain required.\r\n", false
			}
			greeted, extended = true, verb == "EHLO"
			if extended {
				if enabled && !encrypted {
					return "250-" + host + "\r\n250-STARTTLS\r\n250 HELP\r\n", false
				}
				return "250-" + host + "\r\n250 HELP\r\n", false
			}
			return "250 " + host + "\r\n", false
		case "STARTTLS":
			switch {
			case !enabled:
				return "502 Command not implemented.\r\n", false
			case hasArg:
				return "501 STARTTLS takes no parameters.\r\n", false
			case encrypted:
				return "503 TLS already active.\r\n", false
			case !extended:
				return "503 Send EHLO first.\r\n", false
			case buffered:
				// No following plaintext commands can cross the boundary.
				return "503 STARTTLS cannot be pipelined.\r\n", true
			case c.commands >= maxCommands:
				return "454 TLS not available.\r\n", false
			}
			upgrade = true
			return "220 Ready to start TLS\r\n", true
		case "HELP":
			if enabled && !encrypted {
				return "214 EHLO HELO STARTTLS NOOP RSET HELP QUIT\r\n", false
			}
			return "214 EHLO HELO NOOP RSET HELP QUIT\r\n", false
		case "NOOP", "RSET":
			return "250 OK\r\n", false
		case "AUTH":
			// Never parse AUTH arguments. On the opt-in listener both stages
			// retain only a local rejection count, without login evidence.
			if enabled {
				authRefused = true
			} else {
				c.recordLogin("disabled", scenario.Match{})
			}
			return "502 Authentication disabled.\r\n", true
		case "MAIL", "RCPT":
			if !greeted {
				return "503 Send EHLO or HELO first.\r\n", false
			}
			return "554 5.7.1 Mail service unavailable.\r\n", false
		case "DATA", "BDAT":
			// Never transition to a body reader, even if the client pipelines.
			return "554 5.7.1 Message submission disabled.\r\n", true
		case "QUIT":
			return "221 Bye\r\n", true
		default:
			return "502 Command not implemented.\r\n", false
		}
	})
	// AUTH ends this parser stage. Its common command refusal has already
	// been counted, so a concurrent health report cannot show a larger
	// SMTP authentication subtotal than the corresponding refusal total.
	if authRefused {
		c.server.mu.Lock()
		c.server.smtpUpgrades.AuthRefusals++
		c.server.mu.Unlock()
	}
	return upgrade, err
}
