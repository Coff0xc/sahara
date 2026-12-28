package lureproto

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/smtp"
	"net/textproto"
	"strings"
	"testing"
)

func send(t *testing.T, conn net.Conn, text string) {
	t.Helper()
	if _, err := io.WriteString(conn, text); err != nil {
		t.Fatal(err)
	}
}

func expectBytes(t *testing.T, r io.Reader, want string) {
	t.Helper()
	buf := make([]byte, len(want))
	if _, err := io.ReadFull(r, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != want {
		t.Fatalf("got %q, want %q", buf, want)
	}
}

func TestRedisReadOnlyPipeline(t *testing.T) {
	runtime, db := lureRuntime(t)
	s, _ := startLures(t, runtime)
	conn := dial(t, s.Addr("redis"))
	defer conn.Close()
	send(t, conn, "PING\r\n*2\r\n$3\r\nGET\r\n$11\r\ndemo:status\r\n"+
		"GET missing\r\nEXISTS demo:status\r\nTYPE demo:status\r\nTTL missing\r\n"+
		"SET demo:status pending\r\nGET demo:status\r\nSELECT 1\r\nSELECT 0\r\nDBSIZE\r\n")
	expectBytes(t, conn, "+PONG\r\n$5\r\nready\r\n$-1\r\n:1\r\n+string\r\n:-2\r\n"+
		"-ERR unsupported read-only operation\r\n$5\r\nready\r\n-ERR DB index out of range\r\n+OK\r\n:6\r\n")
	send(t, conn, "HELLO 3\r\nGET missing\r\nQUIT\r\n")
	expectBytes(t, conn, "%7\r\n")
	reader := bufio.NewReader(conn)
	// Five bulk value pairs and two numeric values, plus the modules array.
	for range 25 {
		if _, err := reader.ReadString('\n'); err != nil {
			t.Fatal(err)
		}
	}
	expectBytes(t, reader, "_\r\n+OK\r\n")
	if p := s.Stats()["redis"]; p.Commands != 14 || p.Refused != 2 || p.Malformed != 0 {
		t.Fatal(p)
	}
	var count int
	if err := db.DB.QueryRow("SELECT COUNT(*) FROM events").Scan(&count); err != nil || count != 0 {
		t.Fatalf("read-only commands must not invent login events, count=%d err=%v", count, err)
	}
}

func TestFTPAnonymousVirtualDirectory(t *testing.T) {
	runtime, _ := lureRuntime(t)
	s, _ := startLures(t, runtime)
	open := func() *textproto.Conn {
		client := textproto.NewConn(dial(t, s.Addr("ftp")))
		t.Cleanup(func() { _ = client.Close() })
		if _, _, err := client.ReadResponse(220); err != nil {
			t.Fatal(err)
		}
		return client
	}
	step := func(client *textproto.Conn, command string, code int) string {
		t.Helper()
		if err := client.PrintfLine("%s", command); err != nil {
			t.Fatal(err)
		}
		_, msg, err := client.ReadResponse(code)
		if err != nil {
			t.Fatal(err)
		}
		return msg
	}
	first := open()
	if !strings.Contains(step(first, "FEAT", 211), "UTF8") {
		t.Fatal("missing UTF8")
	}
	step(first, "OPTS UTF8 ON", 200)
	step(first, "PWD", 530)
	step(first, "USER anonymous", 230)
	step(first, "TYPE I", 200)
	step(first, "CWD /public", 250)
	if !strings.Contains(step(first, "PWD", 257), "\"/public\"") {
		t.Fatal("directory did not change")
	}
	step(first, "CWD missing", 550)
	second := open()
	step(second, "USER anonymous", 230)
	if !strings.Contains(step(second, "PWD", 257), "\"/\"") {
		t.Fatal("second session inherited directory")
	}
	for _, cmd := range []string{"PASV", "EPSV", "LIST", "RETR sample", "STOR sample"} {
		step(first, cmd, 502)
	}
	step(first, "CDUP", 250)
	step(first, "NOOP", 200)
	step(first, "QUIT", 221)
	step(second, "QUIT", 221)
}

func TestSMTPControlClient(t *testing.T) {
	runtime, _ := lureRuntime(t)
	s, _ := startLures(t, runtime)
	conn := dial(t, s.Addr("smtp"))
	client, err := smtp.NewClient(conn, "localhost")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.Hello("client.invalid"); err != nil {
		t.Fatal(err)
	}
	for _, extension := range []string{"AUTH", "STARTTLS", "PIPELINING"} {
		if ok, _ := client.Extension(extension); ok {
			t.Fatalf("%s advertised", extension)
		}
	}
	if ok, _ := client.Extension("HELP"); !ok {
		t.Fatal("missing HELP")
	}
	if err := client.Noop(); err != nil {
		t.Fatal(err)
	}
	if err := client.Mail("guest@example.invalid"); err == nil || !strings.HasPrefix(err.Error(), "554") {
		t.Fatalf("mail: %v", err)
	}
	if err := client.Reset(); err != nil {
		t.Fatal(err)
	}
	if err := client.Quit(); err != nil {
		t.Fatal(err)
	}
}

func TestNoPasswordPromptsOrMessageBody(t *testing.T) {
	runtime, _ := lureRuntime(t)
	s, _ := startLures(t, runtime)
	for _, tc := range []struct{ kind, command, want string }{
		{"ftp", "USER demo", "530 "},
		{"ftp", "PASS", "503 "},
		{"smtp", "AUTH LOGIN", "502 "},
		{"smtp", "AUTH PLAIN", "502 "},
		{"smtp", "DATA", "554 "},
		{"smtp", "BDAT 0 LAST", "554 "},
	} {
		t.Run(tc.command, func(t *testing.T) {
			conn := dial(t, s.Addr(tc.kind))
			defer conn.Close()
			if got := readConnLine(t, conn); !strings.HasPrefix(got, "220 ") {
				t.Fatal(got)
			}
			send(t, conn, tc.command+"\r\n")
			if got := readConnLine(t, conn); !strings.HasPrefix(got, tc.want) {
				t.Fatal(got)
			}
			expectClosed(t, conn)
		})
	}
	if p := s.Stats()["smtp"]; p.Recorded != 2 || p.Refused != 4 || p.RecordErrors != 0 {
		t.Fatal(p)
	}
}

func TestMySQLGuestReadOnly(t *testing.T) {
	runtime, _ := lureRuntime(t)
	s, _ := startLures(t, runtime)
	conn := dial(t, s.Addr("mysql"))
	defer conn.Close()
	read := func(seq byte) []byte {
		t.Helper()
		var header [4]byte
		if _, err := io.ReadFull(conn, header[:]); err != nil {
			t.Fatal(err)
		}
		if header[3] != seq || header[2] != 0 {
			t.Fatalf("invalid response header %x", header)
		}
		body := make([]byte, binary.LittleEndian.Uint16(header[:2]))
		if _, err := io.ReadFull(conn, body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	if got := read(0); !bytes.HasPrefix(got, []byte("\x0a8.0.36-demo\x00")) {
		t.Fatalf("greeting %x", got)
	}
	greeting := make([]byte, 32)
	binary.LittleEndian.PutUint32(greeting, 0x8201)
	send(t, conn, string(mysqlPacket(1, append(greeting, "demo\x00\x00"...))))
	if got := read(2); got[0] != 0 {
		t.Fatalf("guest rejected %x", got)
	}
	send(t, conn, string(mysqlPacket(0, []byte{0x0e})))
	if got := read(1); got[0] != 0 {
		t.Fatalf("ping %x", got)
	}
	send(t, conn, string(mysqlPacket(0, []byte("\x03SELECT 1;"))))
	for seq, want := range [][]byte{{1}, {3, 'd', 'e', 'f'}, {0xfe}, {1, '1'}, {0xfe}} {
		if got := read(byte(seq + 1)); !bytes.HasPrefix(got, want) {
			t.Fatalf("result %d: %x", seq, got)
		}
	}
	send(t, conn, string(mysqlPacket(0, []byte("\x03SELECT 2"))))
	if got := read(1); !bytes.HasPrefix(got, []byte("\xff\x0a\x05#HY000")) {
		t.Fatalf("query not refused %x", got)
	}
	send(t, conn, string(mysqlPacket(0, []byte{1})))
	expectClosed(t, conn)
	if p := s.Stats()["mysql"]; p.Refused != 1 || p.Recorded != 1 || p.Commands != 4 {
		t.Fatal(p)
	}
}

func TestBoundedFraming(t *testing.T) {
	for _, input := range []string{
		"*0\r\n", "*17\r\n", "*1\r\n$4\r\nPINGxx", "*1\r\n$513\r\n",
		"*16\r\n" + strings.Repeat("$512\r\n"+strings.Repeat("x", 512)+"\r\n", 16),
		"PING\n", strings.Repeat("x", maxLine),
	} {
		if _, err := readRESP(bufio.NewReaderSize(strings.NewReader(input), maxLine)); !errors.Is(err, errMalformed) {
			t.Fatalf("input len=%d err=%v", len(input), err)
		}
	}
	for _, header := range []string{"\x01\x20\x00\x00", "\x00\x00\x00\x00", "\x01\x00\x00\x03"} {
		if _, err := mysqlHeader(strings.NewReader(header), 0); !errors.Is(err, errMalformed) {
			t.Fatal(err)
		}
	}
	// An unexpected header is refused before any variable-length fields.
	body := strings.NewReader("\x2a\x00\x00\x01ignored")
	if ok, err := new(mysqlSession).guest(body); ok || err != nil || body.Len() != 7 {
		t.Fatal("read unexpected payload")
	}
}
