package lureproto

import (
	"path"
	"strconv"
	"strings"

	"github.com/Coff0xc/sahara/internal/scenario"
)

const ftpUnrecognized = "500 Command unrecognized.\r\n"

func (c *session) serveFTP() error {
	// Both directories are in memory. The only mutable state is this
	// connection's current directory, anonymous session and representation.
	dir := "/"
	anonymous := false
	anonymousRecorded := false
	representation := "A N"
	return c.serveFTPText("220 "+c.hostname()+" FTP service ready.\r\n", func(verb, arg string) (string, bool) {
		switch verb {
		case "QUIT", "NOOP", "SYST", "FEAT", "ABOR", "REIN":
			if arg != "" {
				return "501 Command takes no arguments.\r\n", false
			}
		}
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
			if ftpUpperToken(arg) == "UTF8 ON" {
				return "200 UTF8 enabled.\r\n", false
			}
			return "501 Unsupported option.\r\n", false
		case "HELP":
			return ftpHelp(arg), false
		case "REIN":
			anonymous, dir, representation = false, "/", "A N"
			return "220 Control session reinitialized.\r\n", false
		case "STAT":
			if arg != "" {
				if !anonymous {
					return "530 Anonymous session required.\r\n", false
				}
				return "502 File status unavailable.\r\n", false
			}
			login := "No anonymous session"
			if anonymous {
				login = "Anonymous session active"
			}
			return "211-Session status:\r\n " + login + "\r\n TYPE " + representation + "\r\n MODE S\r\n STRU F\r\n Data transfers disabled\r\n211 End\r\n", false
		case "USER":
			if arg == "" {
				return "501 Username required.\r\n", false
			}
			if ftpUpperToken(arg) != "ANONYMOUS" {
				c.recordLogin("disabled", scenario.Match{})
				return "530 Anonymous access only.\r\n", true
			}
			if !anonymousRecorded {
				c.recordLogin("anonymous", scenario.Match{})
				anonymousRecorded = true
			}
			anonymous, dir = true, "/"
			return "230 Anonymous access granted.\r\n", false
		case "PASS", "ACCT":
			return "503 Password authentication disabled.\r\n", true
		case "AUTH":
			return "502 Authentication disabled.\r\n", false
		}
		if !ftpSessionCommand(verb) {
			return ftpUnrecognized, false
		}
		if !anonymous {
			return "530 Anonymous session required.\r\n", false
		}
		switch verb {
		case "PWD", "XPWD":
			if arg != "" {
				return "501 Command takes no arguments.\r\n", false
			}
			return "257 \"" + dir + "\" is the current directory.\r\n", false
		case "CWD", "CDUP":
			if verb == "CDUP" {
				if arg != "" {
					return "501 Command takes no arguments.\r\n", false
				}
				arg = ".."
			}
			if arg == "" {
				return "501 Directory required.\r\n", false
			}
			if strings.ContainsAny(arg, "\r\n\x00") {
				return "550 Directory unavailable.\r\n", false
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
			if arg == "" {
				return "501 Type required.\r\n", false
			}
			token := ftpUpperToken(arg)
			switch token {
			case "A", "A N":
				representation = "A N"
			case "I":
				representation = "I"
			case "L":
				return "501 Logical byte size required.\r\n", false
			default:
				if !strings.HasPrefix(token, "L ") {
					return "504 Type unavailable.\r\n", false
				}
				size, err := strconv.ParseUint(token[2:], 10, 8)
				if err != nil || size == 0 {
					return "501 Invalid logical byte size.\r\n", false
				}
				if size != 8 {
					return "504 Type unavailable.\r\n", false
				}
				representation = "L 8"
			}
			return "200 Type accepted.\r\n", false
		case "MODE":
			if arg == "" {
				return "501 Mode required.\r\n", false
			}
			if ftpUpperToken(arg) != "S" {
				return "504 Mode unavailable.\r\n", false
			}
			return "200 Stream mode selected.\r\n", false
		case "STRU":
			if arg == "" {
				return "501 Structure required.\r\n", false
			}
			if ftpUpperToken(arg) != "F" {
				return "504 Structure unavailable.\r\n", false
			}
			return "200 File structure selected.\r\n", false
		case "ABOR":
			return "225 No transfer in progress.\r\n", false
		case "PORT", "EPRT", "PASV", "EPSV", "LIST", "NLST", "MLSD", "RETR", "STOR":
			return "502 Data transfers disabled.\r\n", false
		default:
			return "502 Command not implemented.\r\n", false
		}
	})
}

// Only recognized session commands may require an anonymous login. The
// additional RFC 959 file operations are recognized but deliberately disabled.
func ftpSessionCommand(verb string) bool {
	switch verb {
	case "PWD", "XPWD", "CWD", "CDUP", "TYPE", "MODE", "STRU", "ABOR",
		"PORT", "EPRT", "PASV", "EPSV", "LIST", "NLST", "MLSD", "RETR", "STOR",
		"SMNT", "STOU", "APPE", "ALLO", "REST", "RNFR", "RNTO", "DELE", "RMD", "MKD", "SITE":
		return true
	default:
		return false
	}
}

// FTP's named control tokens and the fixed anonymous identity are ASCII.
// Leave non-ASCII input unchanged so Unicode case mappings cannot turn it
// into a supported token. Pathnames retain their original UTF-8 bytes.
func ftpUpperToken(value string) string {
	for i := 0; i < len(value); i++ {
		if value[i] >= 0x80 {
			return value
		}
	}
	return strings.ToUpper(value)
}

func ftpHelp(arg string) string {
	switch ftpUpperToken(arg) {
	case "":
		return "214 USER SYST FEAT OPTS HELP REIN TYPE MODE STRU STAT ABOR PWD XPWD CWD CDUP NOOP QUIT\r\n"
	case "USER":
		return "214 USER anonymous starts the anonymous session.\r\n"
	case "SYST":
		return "214 SYST reports the system type.\r\n"
	case "FEAT":
		return "214 FEAT lists supported extensions.\r\n"
	case "OPTS":
		return "214 OPTS UTF8 ON enables UTF-8.\r\n"
	case "HELP":
		return "214 HELP [command] reports command information.\r\n"
	case "REIN":
		return "214 REIN resets the control session and its parameters.\r\n"
	case "TYPE":
		return "214 TYPE A, I or L 8 selects a representation.\r\n"
	case "MODE":
		return "214 MODE S selects stream mode.\r\n"
	case "STRU":
		return "214 STRU F selects file structure.\r\n"
	case "STAT":
		return "214 STAT reports the control session status.\r\n"
	case "ABOR":
		return "214 ABOR reports the status of the transfer to abort.\r\n"
	case "PWD", "XPWD":
		return "214 PWD reports the current directory.\r\n"
	case "CWD":
		return "214 CWD pathname changes the current directory.\r\n"
	case "CDUP":
		return "214 CDUP changes to the parent directory.\r\n"
	case "NOOP":
		return "214 NOOP acknowledges the request without changes.\r\n"
	case "QUIT":
		return "214 QUIT ends the session.\r\n"
	default:
		return "502 No help for command.\r\n"
	}
}
