package lureproto

import (
	"bytes"
	"encoding/binary"
	"io"
	"strings"

	"github.com/Coff0xc/sahara/internal/scenario"
)

const (
	mysqlVersion          = "8.0.36-demo"
	mysqlPlugin           = "mysql_native_password\x00"
	mysqlProtocol41       = 0x0200
	mysqlSecureConnection = 0x8000
	mysqlPluginAuth       = 0x00080000
	mysqlCapabilities     = 1 | mysqlProtocol41 | mysqlSecureConnection | mysqlPluginAuth
)

func (c *session) serveMySQL() error {
	if _, err := c.conn.Write(mysqlHandshake()); err != nil {
		return err
	}
	guest, err := mysqlGuest(c.conn)
	if err != nil {
		return err
	}
	if err = c.allowed(); err != nil {
		return err
	}
	if !guest {
		c.refused()
		c.recordLogin("disabled", scenario.Match{})
		if err = c.allowed(); err != nil {
			return err
		}
		_, err = c.conn.Write(mysqlError(2, 1045, "28000", "Guest session unavailable"))
		return err
	}
	c.recordLogin("anonymous", scenario.Match{})
	if err = c.allowed(); err != nil {
		return err
	}
	if _, err = c.conn.Write(mysqlOK(2)); err != nil {
		return err
	}
	for c.commands < maxCommands {
		n, err := mysqlHeader(c.conn, 0)
		if err != nil {
			return err
		}
		body := make([]byte, n)
		if _, err = io.ReadFull(c.conn, body); err != nil {
			return err
		}
		if err = c.command(); err != nil {
			return err
		}
		var reply []byte
		switch body[0] {
		case 0x01: // COM_QUIT
			if len(body) == 1 {
				return nil
			}
		case 0x0e: // COM_PING
			if len(body) == 1 {
				reply = mysqlOK(1)
			}
		case 0x03: // COM_QUERY. Only literal fixtures, no SQL engine.
			sql := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(string(body[1:])), ";"))
			switch strings.ToUpper(sql) {
			case "SELECT 1":
				reply = mysqlRow("1", "1")
			case "SELECT VERSION()":
				reply = mysqlRow("VERSION()", mysqlVersion)
			case "SELECT DATABASE()":
				reply = mysqlRow("DATABASE()", "")
			case "SHOW DATABASES":
				reply = mysqlRow("Database", "demo")
			}
		}
		if reply == nil {
			c.refused()
			reply = mysqlError(1, 1290, "HY000", "Only fixed read-only queries are supported")
		}
		if _, err = c.conn.Write(reply); err != nil {
			return err
		}
	}
	return errLimit
}

// mysqlGuest accepts exactly a protocol-4.1 demo greeting with zero-length
// authentication data. Reject other lengths before reading a variable payload.
// No password exchange, challenge verification, attributes or plugin switching.
func mysqlGuest(r io.Reader) (bool, error) {
	n, err := mysqlHeader(r, 1)
	if err != nil {
		return false, err
	}
	const guest = "demo\x00\x00"
	const short = 32 + len(guest)
	if n != short && n != short+len(mysqlPlugin) {
		return false, nil
	}
	var fixed [32]byte
	if _, err = io.ReadFull(r, fixed[:]); err != nil {
		return false, err
	}
	flags := binary.LittleEndian.Uint32(fixed[:])
	if flags&(mysqlProtocol41|mysqlSecureConnection) != (mysqlProtocol41|mysqlSecureConnection) ||
		flags&(0x0008|0x0800|0x00100000) != 0 {
		return false, nil
	} // DB, TLS or attributes
	expected := guest
	if flags&mysqlPluginAuth != 0 {
		expected += mysqlPlugin
	}
	if n != 32+len(expected) {
		return false, nil
	}
	// Stop immediately at the first non-guest byte, including a nonzero auth
	// length. Never read a password response into a packet buffer.
	var b [1]byte
	for i := 0; i < len(expected); i++ {
		if _, err = io.ReadFull(r, b[:]); err != nil {
			return false, err
		}
		if b[0] != expected[i] {
			return false, nil
		}
	}
	return true, nil
}

func mysqlHeader(r io.Reader, seq byte) (int, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, err
	}
	n := int(header[0]) | int(header[1])<<8 | int(header[2])<<16
	if n == 0 || n > maxCommand || header[3] != seq {
		return 0, errMalformed
	}
	return n, nil
}

func mysqlHandshake() []byte {
	p := bytes.NewBuffer(nil)
	p.WriteByte(10)
	p.WriteString(mysqlVersion + "\x00")
	_ = binary.Write(p, binary.LittleEndian, uint32(1))
	p.WriteString("12345678\x00")
	_ = binary.Write(p, binary.LittleEndian, uint16(mysqlCapabilities&0xffff))
	p.WriteByte(33)
	_ = binary.Write(p, binary.LittleEndian, uint16(2))
	_ = binary.Write(p, binary.LittleEndian, uint16(mysqlCapabilities>>16))
	p.WriteByte(21)
	p.Write(make([]byte, 10))
	p.WriteString("123456789012\x00" + mysqlPlugin)
	return mysqlPacket(0, p.Bytes())
}

func mysqlPacket(seq byte, payload []byte) []byte {
	n := len(payload)
	return append([]byte{byte(n), byte(n >> 8), byte(n >> 16), seq}, payload...)
}

func mysqlOK(seq byte) []byte {
	return mysqlPacket(seq, []byte{0, 0, 0, 2, 0, 0, 0})
}

func mysqlError(seq byte, code uint16, state, message string) []byte {
	return mysqlPacket(seq, append([]byte{0xff, byte(code), byte(code >> 8)}, "#"+state+message...))
}

// mysqlRow emits a single column text result. All fields are short fixed
// strings; an empty value is the SQL NULL marker (no database selected).
func mysqlRow(name, value string) []byte {
	column := []byte{3, 'd', 'e', 'f', 0, 0, 0, byte(len(name))}
	column = append(column, name...)
	column = append(column, 0, 0x0c, 33, 0, 64, 0, 0, 0, 0xfd, 0, 0, 0, 0, 0)
	row := append([]byte{byte(len(value))}, value...)
	if value == "" {
		row = []byte{0xfb}
	}
	eof := []byte{0xfe, 0, 0, 2, 0}
	var result []byte
	for i, payload := range [][]byte{{1}, column, eof, row, eof} {
		result = append(result, mysqlPacket(byte(i+1), payload)...)
	}
	return result
}
