package lureproto

import (
	"path"
	"strings"

	"github.com/Coff0xc/sahara/internal/scenario"
)

func (c *session) serveFTP() error {
	// Both directories are in memory. The only mutable state is this
	// connection's current directory and anonymous greeting.
	dir := "/"
	anonymous := false
	return c.serveText("220 "+c.hostname()+" FTP service ready.\r\n", func(verb, arg string) (string, bool) {
		switch verb {
		case "QUIT":
			return "221 Goodbye.\r\n", true
		case "NOOP":
			return "200 OK\r\n", false
		case "SYST":
			return "215 UNIX Type: L8\r\n", false
		case "FEAT":
			return "211-Features:\r\n UTF8\r\n211 End\r\n", false
		case "OPTS":
			if strings.EqualFold(arg, "UTF8 ON") {
				return "200 UTF8 enabled.\r\n", false
			}
			return "501 Unsupported option.\r\n", false
		case "HELP":
			return "214 USER SYST FEAT OPTS TYPE PWD CWD CDUP NOOP QUIT\r\n", false
		case "USER":
			if !strings.EqualFold(arg, "anonymous") {
				c.recordLogin("disabled", scenario.Match{})
				return "530 Anonymous access only.\r\n", true
			}
			if !anonymous {
				c.recordLogin("anonymous", scenario.Match{})
			}
			anonymous, dir = true, "/"
			return "230 Anonymous access granted.\r\n", false
		case "PASS", "ACCT":
			return "503 Password authentication disabled.\r\n", true
		case "AUTH":
			return "502 Authentication disabled.\r\n", false
		}
		if !anonymous {
			return "530 Anonymous session required.\r\n", false
		}
		switch verb {
		case "PWD", "XPWD":
			return "257 \"" + dir + "\" is the current directory.\r\n", false
		case "CWD", "CDUP":
			if verb == "CDUP" {
				arg = ".."
			}
			if arg == "" {
				return "501 Directory required.\r\n", false
			}
			dest := path.Clean(arg)
			if !path.IsAbs(arg) {
				dest = path.Join(dir, arg)
			}
			if dest != "/" && dest != "/public" {
				return "550 Directory unavailable.\r\n", false
			}
			dir = dest
			return "250 Directory changed.\r\n", false
		case "TYPE":
			switch strings.ToUpper(arg) {
			case "I", "A", "A N":
				return "200 Type accepted.\r\n", false
			default:
				return "504 Type unavailable.\r\n", false
			}
		case "PORT", "EPRT", "PASV", "EPSV", "LIST", "NLST", "MLSD", "RETR", "STOR":
			return "502 Data transfers disabled.\r\n", false
		default:
			return "502 Command not implemented.\r\n", false
		}
	})
}
