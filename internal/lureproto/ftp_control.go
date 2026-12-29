package lureproto

import (
	"bufio"
	"bytes"
	"errors"
	"io"
)

// The FTP control connection uses Telnet framing. Refuse unsupported
// options without mixing Telnet control bytes into FTP command text.
type ftpControlFrame struct {
	session  *session
	controls int
	data     [maxLine]byte
}

func (f *ftpControlFrame) readLine(reader *bufio.Reader) (line []byte, err error) {
	defer func() {
		if err != nil {
			clear(f.data[:])
		}
	}()
	n := 0
	for n < len(f.data) {
		b, err := reader.ReadByte()
		if err != nil {
			if n > 0 && errors.Is(err, io.EOF) {
				return nil, io.ErrUnexpectedEOF
			}
			return nil, err
		}
		if b == telnetIAC {
			literal, err := f.control(reader, &n)
			if err != nil {
				return nil, err
			}
			if !literal {
				continue
			}
		}
		f.data[n] = b
		n++
		if b == '\n' {
			if n >= 2 && f.data[n-2] == '\r' {
				return validateFTPTextFrame(f.data[:n])
			}
			if ftpPathArgumentStart(f.data[:n]) < 0 {
				return nil, errMalformed
			}
		}
	}
	return nil, errMalformed
}

// RFC 2640 distinguishes CRLF framing from CR-NUL and LF inside pathname
// arguments. Only recognized pathname-bearing commands use that encoding.
func ftpPathArgumentStart(line []byte) int {
	separator := bytes.IndexByte(line, ' ')
	if separator < 1 {
		return -1
	}
	switch ftpUpperToken(string(line[:separator])) {
	case "CWD", "STAT", "LIST", "NLST", "MLSD", "RETR", "STOR", "STOU", "APPE",
		"RNFR", "RNTO", "DELE", "MKD", "RMD", "SMNT":
		return separator + 1
	default:
		return -1
	}
}

func validateFTPTextFrame(line []byte) ([]byte, error) {
	if !bytes.HasSuffix(line, []byte("\r\n")) {
		clear(line)
		return nil, errMalformed
	}
	data := line[:len(line)-2]
	start := ftpPathArgumentStart(data)
	if start < 0 {
		return validateTextFrame(line)
	}
	// Decode in place after the complete, bounded wire frame is received.
	// The decoded pathname is passed to the existing virtual-directory checks.
	write := start
	for read := start; read < len(data); read++ {
		b := data[read]
		switch b {
		case 0:
			clear(line)
			return nil, errMalformed
		case '\r':
			if read+1 >= len(data) || data[read+1] != 0 {
				clear(line)
				return nil, errMalformed
			}
			read++
		}
		data[write] = b
		write++
	}
	clear(line[write:])
	return data[:write], nil
}

func (f *ftpControlFrame) control(reader *bufio.Reader, n *int) (bool, error) {
	if f.controls >= maxTelnetControls {
		return false, errLimit
	}
	f.controls++
	if err := f.session.allowed(); err != nil {
		return false, err
	}
	command, err := readFTPControlByte(reader)
	if err != nil {
		return false, err
	}
	switch command {
	case telnetIAC:
		return true, nil
	case telnetNOP, telnetDM, telnetGA:
		return false, nil
	case telnetIP:
		clear(f.data[:*n])
		*n = 0
		return false, nil
	case telnetDO, telnetDONT, telnetWILL, telnetWONT:
		option, err := readFTPControlByte(reader)
		if err != nil {
			return false, err
		}
		if command == telnetDONT || command == telnetWONT {
			return false, nil
		}
		if err = f.session.allowed(); err != nil {
			return false, err
		}
		reply := telnetWONT
		if command == telnetWILL {
			reply = telnetDONT
		}
		return false, f.session.reply(string([]byte{telnetIAC, reply, option}))
	default:
		// No options have been enabled, so unsupported controls and
		// subnegotiations cannot enter the FTP command stream.
		return false, errMalformed
	}
}

func readFTPControlByte(reader *bufio.Reader) (byte, error) {
	b, err := reader.ReadByte()
	if errors.Is(err, io.EOF) {
		return 0, io.ErrUnexpectedEOF
	}
	return b, err
}
