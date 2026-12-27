package lureproto

import (
	"bufio"
	"fmt"
	"io"
	"strings"
)

const (
	telnetSE          byte = 240
	telnetNOP         byte = 241
	telnetDM          byte = 242
	telnetBreak       byte = 243
	telnetIP          byte = 244
	telnetAO          byte = 245
	telnetAYT         byte = 246
	telnetEC          byte = 247
	telnetEL          byte = 248
	telnetGA          byte = 249
	telnetSB          byte = 250
	telnetWILL        byte = 251
	telnetWONT        byte = 252
	telnetDO          byte = 253
	telnetDONT        byte = 254
	telnetIAC         byte = 255
	telnetSGA         byte = 3
	maxTelnetControls      = 48
	maxSubnegotiation      = 128
)

type optionState byte

const (
	disabled optionState = iota
	offered
	enabled
)

type statusReader struct {
	session             *session
	reader              *bufio.Reader
	telnet              bool
	local, remote       optionState
	controls, remaining int
}

func (c *session) serveStatus(telnet bool) error {
	r := statusReader{session: c, telnet: telnet, remaining: maxCommand, reader: bufio.NewReaderSize(io.LimitReader(c.conn, maxCommand), maxLine)}
	if telnet {
		r.local, r.remote = offered, offered
		if err := r.write(string([]byte{telnetIAC, telnetWILL, telnetSGA, telnetIAC, telnetDO, telnetSGA})); err != nil {
			return err
		}
	}
	page := &c.server.status
	cursor := statusCursor{page: page}
	if err := r.reply("220 "+page.Service+" status. Read only. Type HELP.\r\n", false); err != nil {
		return err
	}
	for c.commands < maxCommands {
		line, err := r.line()
		if err != nil {
			return c.malformed(err, "500 Invalid frame.\r\n")
		}
		if err = c.command(); err != nil {
			return err
		}
		response, done := c.statusQuery(&cursor, line)
		if err = r.reply(response, done); err != nil || done {
			return err
		}
	}
	return errLimit
}

func (c *session) statusQuery(cursor *statusCursor, line string) (string, bool) {
	page := cursor.page
	view := page.views[cursor.position]
	cmd, arg, hasArg := strings.Cut(strings.ToLower(line), " ")
	if !hasArg {
		if page.Schema == statusSchemaV2 && (cmd == "phase" || cmd == "next" || cmd == "prev") {
			return cursor.browse(c, cmd), false
		}
		switch cmd {
		case "help":
			c.count(func(p *ProtocolStats) { p.Help++ })
			if page.Schema == statusSchemaV2 {
				return "200 HELP STATUS LIST SHOW <component> VERSION PHASE NEXT PREV QUIT\r\n", false
			}
			return "200 HELP STATUS LIST SHOW <component> VERSION QUIT\r\n", false
		case "status":
			c.count(func(p *ProtocolStats) { p.Status++ })
			return fmt.Sprintf("200 %s state=%s components=%d\r\n", page.Service, view.state, len(view.components)), false
		case "list":
			c.count(func(p *ProtocolStats) { p.List++ })
			names := make([]string, len(page.Components))
			for i := range page.Components {
				names[i] = page.Components[i].Name
			}
			return "200 " + strings.Join(names, " ") + "\r\n", false
		case "version":
			c.count(func(p *ProtocolStats) { p.Version++ })
			return "200 " + page.Service + " " + page.Version + "\r\n", false
		case "quit":
			c.count(func(p *ProtocolStats) { p.Quit++ })
			return "221 Bye.\r\n", true
		}
	} else if cmd == "show" && statusIdentifier(arg) {
		for _, component := range view.components {
			if component.Name == arg {
				c.count(func(p *ProtocolStats) { p.Show++ })
				return fmt.Sprintf("200 %s state=%s jobs=%d capacity=%d\r\n", component.Name, component.State, component.Jobs, component.Capacity), false
			}
		}
		c.refused()
		return "404 Component unavailable.\r\n", false
	}
	// End unsupported conversations immediately. In particular, no login,
	// authentication, upload or free-form content mode is ever entered.
	c.refused()
	return "500 Unsupported query.\r\n", true
}

func (r *statusReader) write(s string) error {
	if err := r.session.allowed(); err != nil {
		return err
	}
	return r.session.reply(s)
}

func (r *statusReader) reply(s string, final bool) error {
	if r.telnet && !final && r.local != enabled {
		s += "\xff\xf9"
	}
	return r.write(s)
}

func (r *statusReader) next(required bool) (byte, error) {
	if r.remaining <= 0 {
		return 0, errLimit
	}
	b, err := r.reader.ReadByte()
	if required && err == io.EOF {
		return 0, io.ErrUnexpectedEOF
	}
	r.remaining--
	return b, err
}

func (r *statusReader) line() (string, error) {
	var data [maxLine - 2]byte
	defer clear(data[:])
	n := 0
	cr := false
	for {
		b, err := r.next(n > 0 || cr)
		if err != nil {
			return "", err
		}
		if r.telnet && b == telnetIAC {
			if err = r.control(&n); err != nil {
				return "", err
			}
			continue
		}
		if cr {
			if b == '\n' || (r.telnet && b == 0) {
				return string(data[:n]), nil
			}
			return "", errMalformed
		}
		switch {
		case b == '\r':
			cr = true
		case r.telnet && b == '\n':
			return string(data[:n]), nil
		case r.telnet && (b == 8 || b == 127):
			if n > 0 {
				n--
			}
		case b < 32 || b > 126 || n == len(data):
			return "", errMalformed
		default:
			data[n] = b
			n++
		}
	}
}

func (r *statusReader) control(n *int) error {
	if r.controls >= maxTelnetControls {
		return errLimit
	}
	r.controls++
	if err := r.session.allowed(); err != nil {
		return err
	}
	cmd, err := r.next(true)
	if err != nil {
		return err
	}
	switch cmd {
	case telnetDO, telnetDONT, telnetWILL, telnetWONT:
		option, err := r.next(true)
		if err != nil {
			return err
		}
		r.session.count(func(p *ProtocolStats) { p.Negotiations++ })
		return r.negotiate(cmd, option)
	case telnetSB:
		// No subnegotiation is requested. Consume bounded, properly
		// terminated frames without interpreting or retaining their data.
		return r.discardSubnegotiation()
	case telnetNOP, telnetDM, telnetGA:
		return nil
	case telnetAYT:
		return r.reply("200 Online.\r\n", false)
	case telnetEC:
		if *n > 0 {
			*n -= 1
		}
		return nil
	case telnetEL:
		*n = 0
		return nil
	case telnetBreak, telnetIP, telnetAO:
		return io.EOF
	default:
		// An escaped 0xff represents non-ASCII data. Binary mode is off.
		return errMalformed
	}
}

func (r *statusReader) negotiate(cmd, option byte) error {
	state, yes, no := &r.local, telnetWILL, telnetWONT
	if cmd == telnetWILL || cmd == telnetWONT {
		state, yes, no = &r.remote, telnetDO, telnetDONT
	}
	positive := cmd == telnetDO || cmd == telnetWILL
	send := func(verb byte) error { return r.write(string([]byte{telnetIAC, verb, option})) }
	if option != telnetSGA {
		if positive {
			return send(no)
		}
		return nil
	}
	previous := *state
	if positive {
		*state = enabled
		if previous == disabled {
			return send(yes)
		}
	} else {
		*state = disabled
		if previous == enabled {
			return send(no)
		}
	}
	return nil
}

func (r *statusReader) discardSubnegotiation() error {
	if _, err := r.next(true); err != nil {
		return err
	} // option
	for i := 0; i <= maxSubnegotiation; i++ {
		b, err := r.next(true)
		if err != nil {
			return err
		}
		if b != telnetIAC {
			continue
		}
		b, err = r.next(true)
		if err != nil {
			return err
		}
		if b == telnetSE {
			return nil
		}
		if b != telnetIAC {
			return errMalformed
		}
	}
	return errLimit
}
