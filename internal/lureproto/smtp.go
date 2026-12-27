package lureproto

import "github.com/Coff0xc/sahara/internal/scenario"

func (c *session) serveSMTP() error {
	host := c.hostname()
	greeted := false
	return c.serveText("220 "+host+" ESMTP\r\n", func(verb, arg string) (string, bool) {
		switch verb {
		case "EHLO", "HELO":
			if arg == "" {
				return "501 Domain required.\r\n", false
			}
			greeted = true
			if verb == "EHLO" {
				return "250-" + host + "\r\n250 HELP\r\n", false
			}
			return "250 " + host + "\r\n", false
		case "HELP":
			return "214 EHLO HELO NOOP RSET HELP QUIT\r\n", false
		case "NOOP", "RSET":
			return "250 OK\r\n", false
		case "AUTH":
			c.recordLogin("disabled", scenario.Match{})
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
}
