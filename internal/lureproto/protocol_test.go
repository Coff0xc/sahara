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
	"slices"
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
	step(first, "SYST", 215)
	for _, cmd := range []string{"FEAT extra", "SYST extra", "NOOP extra", "QUIT extra", "USER"} {
		step(first, cmd, 501)
	}
	if !strings.Contains(step(first, "HELP", 214), "HELP") {
		t.Fatal("help does not list the supported HELP command")
	}
	if help := step(first, "HELP CWD", 214); !strings.Contains(help, "CWD pathname") || strings.Contains(help, "FEAT") {
		t.Fatal("command-specific help did not describe CWD")
	}
	step(first, "HELP missing", 502)
	if p := s.Stats()["ftp"]; p.Recorded+p.Queued+p.RecordErrors != 0 {
		t.Fatal("malformed command created a login observation", p)
	}
	step(first, "OPTS UTF8 ON", 200)
	step(first, "PWD", 530)
	step(first, "USER anonymous", 230)
	for _, cmd := range []string{"PWD extra", "XPWD extra", "CDUP extra", "TYPE"} {
		step(first, cmd, 501)
	}
	step(first, "TYPE I", 200)
	step(first, "CWD /public", 250)
	if !strings.Contains(step(first, "PWD", 257), "\"/public\"") {
		t.Fatal("directory did not change")
	}
	if !strings.Contains(step(first, "XPWD", 257), "\"/public\"") {
		t.Fatal("alternate directory query returned a different path")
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

func TestFTPDisabledDataOperationsLeaveControlSessionUsable(t *testing.T) {
	runtime, _ := lureRuntime(t)
	s, _ := startLures(t, runtime)
	client := textproto.NewConn(dial(t, s.Addr("ftp")))
	defer client.Close()
	if _, _, err := client.ReadResponse(220); err != nil {
		t.Fatal(err)
	}
	step := func(command string, code int) string {
		t.Helper()
		if err := client.PrintfLine("%s", command); err != nil {
			t.Fatal(err)
		}
		_, message, err := client.ReadResponse(code)
		if err != nil {
			t.Fatal(err)
		}
		return message
	}
	features := step("FEAT", 211)
	for _, feature := range []string{"AUTH", "MLST", "REST", "EPSV"} {
		if strings.Contains(features, feature) {
			t.Fatalf("advertised disabled extension %q", feature)
		}
	}
	step("AUTH TLS", 502)
	step("USER anonymous", 230)
	step("CWD", 501)
	step("CWD /public", 250)
	for _, command := range []string{
		"PORT 127,0,0,1,20,20", "EPRT |1|127.0.0.1|5140|", "PASV", "EPSV",
		"LIST", "NLST", "MLSD", "RETR sample", "STOR sample", "APPE sample", "STOU",
		"RNFR sample", "RNTO sample", "DELE sample", "MKD sample", "RMD sample",
	} {
		step(command, 502)
	}
	if pwd := step("PWD", 257); !strings.Contains(pwd, `"/public"`) {
		t.Fatal("disabled file operation changed the virtual directory")
	}
	step("NOOP", 200)
	step("QUIT", 221)
}

func TestFTPHelpCommandContract(t *testing.T) {
	runtime, _ := lureRuntime(t)
	s, _ := startLures(t, runtime)
	client := textproto.NewConn(dial(t, s.Addr("ftp")))
	defer client.Close()
	if _, _, err := client.ReadResponse(220); err != nil {
		t.Fatal(err)
	}
	step := func(command string, code int) string {
		t.Helper()
		if err := client.PrintfLine("%s", command); err != nil {
			t.Fatal(err)
		}
		_, message, err := client.ReadResponse(code)
		if err != nil {
			t.Fatal(err)
		}
		return message
	}
	commands := []string{"USER", "SYST", "FEAT", "OPTS", "HELP", "REIN", "TYPE", "MODE", "STRU", "STAT", "ABOR", "PWD", "XPWD", "CWD", "CDUP", "NOOP", "QUIT"}
	list := strings.Fields(step("HELP", 214))
	if len(list) != len(commands) {
		t.Fatal("FTP HELP lists unexpected commands", list)
	}
	for _, command := range commands {
		if !slices.Contains(list, command) {
			t.Fatalf("FTP HELP omits %s", command)
		}
		if description := step("HELP "+command, 214); description == "" {
			t.Fatalf("FTP HELP %s has no description", command)
		}
	}
	step("HELP unknown", 502)
	step("NOOP", 200)
	step("QUIT", 221)
	if p := s.Stats()["ftp"]; p.Recorded+p.Queued+p.RecordErrors != 0 {
		t.Fatal("FTP help created a login observation", p)
	}
}

func TestFTPControlChannelNegotiation(t *testing.T) {
	runtime, _ := lureRuntime(t)
	s, _ := startLures(t, runtime)
	conn := dial(t, s.Addr("ftp"))
	defer conn.Close()
	reader := bufio.NewReader(conn)
	if banner, err := reader.ReadString('\n'); err != nil || !strings.HasPrefix(banner, "220 ") {
		t.Fatalf("FTP greeting: %q, %v", banner, err)
	}

	// FTP's control channel uses Telnet framing. Unsupported options must
	// be refused without consuming or changing the adjacent FTP command.
	request := []byte{telnetIAC, telnetWILL, 1, 'N', 'O', telnetIAC, telnetDO, telnetSGA, 'O', 'P', '\r', '\n'}
	send(t, conn, string(request))
	expectBytes(t, reader, string([]byte{telnetIAC, telnetDONT, 1, telnetIAC, telnetWONT, telnetSGA})+"200 OK\r\n")

	// Negative negotiations require no response. An in-band NOP also has
	// no effect on the text command in progress.
	request = []byte{telnetIAC, telnetWONT, 1, telnetIAC, telnetDONT, telnetSGA, 'N', 'O', telnetIAC, telnetNOP, 'O', 'P', '\r', '\n'}
	send(t, conn, string(request))
	expectBytes(t, reader, "200 OK\r\n")
	request = append([]byte("SYST partial"), telnetIAC, telnetIP, telnetIAC, telnetDM)
	request = append(request, []byte("NOOP\r\n")...)
	send(t, conn, string(request))
	expectBytes(t, reader, "200 OK\r\n")
	send(t, conn, "QUIT\r\n")
	expectBytes(t, reader, "221 Goodbye.\r\n")
	if p := s.Stats()["ftp"]; p.Commands != 4 || p.Refused != 0 || p.Malformed != 0 || p.Recorded+p.Queued+p.RecordErrors != 0 {
		t.Fatal("FTP control negotiation changed command or login accounting", p)
	}

	limited := dial(t, s.Addr("ftp"))
	defer limited.Close()
	if _, err := bufio.NewReader(limited).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	send(t, limited, strings.Repeat(string([]byte{telnetIAC, telnetNOP}), maxTelnetControls+1))
	expectClosed(t, limited)
}

func TestFTPControlParametersAndStatus(t *testing.T) {
	runtime, _ := lureRuntime(t)
	s, _ := startLures(t, runtime)
	open := func() *textproto.Conn {
		t.Helper()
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
		_, message, err := client.ReadResponse(code)
		if err != nil {
			t.Fatal(err)
		}
		return message
	}
	first := open()
	step(first, "USER anonymous", 230)
	step(first, "TYPE L 8", 200)
	step(first, "MODE S", 200)
	step(first, "STRU F", 200)
	step(first, "MODE B", 504)
	step(first, "STRU R", 504)
	step(first, "MODE", 501)
	step(first, "STRU", 501)
	status := step(first, "STAT", 211)
	for _, field := range []string{"TYPE L 8", "MODE S", "STRU F", "Data transfers disabled"} {
		if !strings.Contains(status, field) {
			t.Fatalf("missing session status field %q", field)
		}
	}
	step(first, "ABOR", 225)
	step(first, "CWD  /public", 550)
	if pwd := step(first, "PWD", 257); !strings.Contains(pwd, `"/"`) {
		t.Fatal("rejected path changed the current directory")
	}
	step(first, "CWD /public", 250)
	step(first, "STAT /public", 502)
	second := open()
	if status := step(second, "STAT", 211); !strings.Contains(status, "TYPE A N") {
		t.Fatal("new connection did not retain its default representation")
	}
	step(second, "QUIT", 221)
	step(first, "QUIT", 221)
}

func TestFTPSessionReinitialize(t *testing.T) {
	runtime, _ := lureRuntime(t)
	s, _ := startLures(t, runtime)
	conn := dial(t, s.Addr("ftp"))
	client := textproto.NewConn(conn)
	t.Cleanup(func() { _ = client.Close() })
	if _, _, err := client.ReadResponse(220); err != nil {
		t.Fatal(err)
	}
	step := func(client *textproto.Conn, command string, code int) string {
		t.Helper()
		if err := client.PrintfLine("%s", command); err != nil {
			t.Fatal(err)
		}
		_, message, err := client.ReadResponse(code)
		if err != nil {
			t.Fatal(err)
		}
		return message
	}
	step(client, "STAT /public", 530)
	step(client, "HELP REIN", 214)
	step(client, "USER anonymous", 230)
	step(client, "CWD /public", 250)
	step(client, "TYPE I", 200)
	step(client, "REIN extra", 501)
	if pwd := step(client, "PWD", 257); !strings.Contains(pwd, `"/public"`) {
		t.Fatal("invalid reset changed session directory")
	}
	if status := step(client, "STAT", 211); !strings.Contains(status, "TYPE I") {
		t.Fatal("invalid reset changed the representation")
	}
	step(client, "REIN", 220)
	step(client, "PWD", 530)
	status := step(client, "STAT", 211)
	if !strings.Contains(status, "No anonymous session") || !strings.Contains(status, "TYPE A N") {
		t.Fatal("reinitialization did not restore session defaults")
	}
	step(client, "USER anonymous", 230)
	if pwd := step(client, "PWD", 257); !strings.Contains(pwd, `"/"`) {
		t.Fatal("reinitialized session retained its old directory")
	}
	step(client, "QUIT", 221)
	if p := s.Stats()["ftp"]; p.Recorded+p.Queued+p.RecordErrors != 1 {
		t.Fatal("reinitialization changed the per-connection login accounting", p)
	}

	limited := dial(t, s.Addr("ftp"))
	budget := textproto.NewConn(limited)
	t.Cleanup(func() { _ = budget.Close() })
	if _, _, err := budget.ReadResponse(220); err != nil {
		t.Fatal(err)
	}
	for range maxCommands {
		step(budget, "REIN", 220)
	}
	expectClosed(t, limited)
}

func TestFTPUnsupportedCommandRecovery(t *testing.T) {
	runtime, _ := lureRuntime(t)
	s, _ := startLures(t, runtime)
	client := textproto.NewConn(dial(t, s.Addr("ftp")))
	defer client.Close()
	if _, _, err := client.ReadResponse(220); err != nil {
		t.Fatal(err)
	}
	step := func(command string, code int) string {
		t.Helper()
		if err := client.PrintfLine("%s", command); err != nil {
			t.Fatal(err)
		}
		_, message, err := client.ReadResponse(code)
		if err != nil {
			t.Fatal(err)
		}
		return message
	}
	for _, command := range []string{"CLNT reference-client", "XTEST", "NO0P", "ſYST"} {
		step(command, 500)
	}
	step("PWD", 530)
	step("LIST", 530)
	step("NOOP", 200)
	step("FEAT", 211)
	if p := s.Stats()["ftp"]; p.Recorded+p.Queued+p.RecordErrors != 0 {
		t.Fatal("capability probes created a login observation", p)
	}
	step("USER anonymous", 230)
	for _, command := range []string{"CLNT reference-client", "XTEST", "NO0P", "ſYST"} {
		step(command, 500)
	}
	step("DELE sample", 502)
	step("CWD /missing", 550)
	step("CWD /public", 250)
	if pwd := step("PWD", 257); !strings.Contains(pwd, `"/public"`) {
		t.Fatal("command rejection prevented normal directory navigation")
	}
	step("NOOP", 200)
	step("QUIT", 221)
}

func TestFTPStateRecoveryAfterRejectedCommandsAndDisconnect(t *testing.T) {
	runtime, _ := lureRuntime(t)
	s, _ := startLures(t, runtime)
	open := func() (net.Conn, *textproto.Conn) {
		t.Helper()
		conn := dial(t, s.Addr("ftp"))
		client := textproto.NewConn(conn)
		t.Cleanup(func() { _ = client.Close() })
		if _, _, err := client.ReadResponse(220); err != nil {
			t.Fatal(err)
		}
		return conn, client
	}
	step := func(client *textproto.Conn, command string, code int) string {
		t.Helper()
		if err := client.PrintfLine("%s", command); err != nil {
			t.Fatal(err)
		}
		_, message, err := client.ReadResponse(code)
		if err != nil {
			t.Fatal(err)
		}
		return message
	}
	conn, first := open()
	step(first, "USER anonymous", 230)
	step(first, "CWD /public", 250)
	step(first, "TYPE I", 200)
	step(first, "CWD /missing", 550)
	step(first, "TYPE Z", 504)
	step(first, "MODE B", 504)
	step(first, "STRU R", 504)
	step(first, "OPTS missing", 501)
	step(first, "ABOR", 225)
	if pwd := step(first, "PWD", 257); !strings.Contains(pwd, `"/public"`) {
		t.Fatal("rejected operation changed the directory")
	}
	status := step(first, "STAT", 211)
	for _, field := range []string{"Anonymous session active", "TYPE I", "MODE S", "STRU F"} {
		if !strings.Contains(status, field) {
			t.Fatalf("rejected operation changed session state: missing %q", field)
		}
	}
	step(first, "NOOP", 200)

	// A client may disconnect midway through a command. Incomplete input
	// must not change state or survive into a later transport connection.
	send(t, conn, "TYPE ")
	if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	expectClosed(t, conn)
	_ = first.Close()
	_, second := open()
	status = step(second, "STAT", 211)
	for _, field := range []string{"No anonymous session", "TYPE A N", "MODE S", "STRU F"} {
		if !strings.Contains(status, field) {
			t.Fatalf("new connection inherited session state: missing %q", field)
		}
	}
	step(second, "USER anonymous", 230)
	if pwd := step(second, "PWD", 257); !strings.Contains(pwd, `"/"`) {
		t.Fatal("new connection inherited the previous directory")
	}
	step(second, "TYPE A N", 200)
	step(second, "CWD public", 250)
	step(second, "QUIT", 221)
	if p := s.Stats()["ftp"]; p.Malformed != 1 || p.Recorded+p.Queued+p.RecordErrors != 2 {
		t.Fatal("unexpected disconnect or login accounting", p)
	}
}

func TestFTPASCIIParametersAndUTF8Paths(t *testing.T) {
	runtime, _ := lureRuntime(t)
	s, _ := startLures(t, runtime)
	open := func() (net.Conn, *textproto.Conn) {
		t.Helper()
		conn := dial(t, s.Addr("ftp"))
		client := textproto.NewConn(conn)
		t.Cleanup(func() { _ = client.Close() })
		if _, _, err := client.ReadResponse(220); err != nil {
			t.Fatal(err)
		}
		return conn, client
	}
	step := func(client *textproto.Conn, command string, code int) string {
		t.Helper()
		if err := client.PrintfLine("%s", command); err != nil {
			t.Fatal(err)
		}
		_, message, err := client.ReadResponse(code)
		if err != nil {
			t.Fatal(err)
		}
		return message
	}
	_, first := open()
	step(first, "OPTS utf8 on", 200)
	step(first, "USER ANONYMOUS", 230)
	step(first, "TYPE a n", 200)
	step(first, "TYPE ı", 504)
	step(first, "MODE ſ", 504)
	step(first, "HELP ſYST", 502)
	if status := step(first, "STAT", 211); !strings.Contains(status, "TYPE A N") {
		t.Fatal("invalid control token changed representation")
	}
	step(first, "CWD /public", 250)
	step(first, "CWD /不存在", 550)
	if pwd := step(first, "PWD", 257); !strings.Contains(pwd, `"/public"`) {
		t.Fatal("unavailable UTF-8 path changed directory")
	}
	step(first, "TYPE i", 200)
	step(first, "MODE s", 200)
	step(first, "STRU f", 200)
	step(first, "HELP syst", 214)
	step(first, "QUIT", 221)

	conn, second := open()
	step(second, "USER anonymouſ", 530)
	expectClosed(t, conn)
}

func TestFTPLocalByteSizeSyntax(t *testing.T) {
	runtime, _ := lureRuntime(t)
	s, _ := startLures(t, runtime)
	client := textproto.NewConn(dial(t, s.Addr("ftp")))
	defer client.Close()
	if _, _, err := client.ReadResponse(220); err != nil {
		t.Fatal(err)
	}
	step := func(command string, code int) string {
		t.Helper()
		if err := client.PrintfLine("%s", command); err != nil {
			t.Fatal(err)
		}
		_, message, err := client.ReadResponse(code)
		if err != nil {
			t.Fatal(err)
		}
		return message
	}
	step("USER anonymous", 230)
	step("TYPE L 08", 200)
	step("TYPE l 008", 200)
	step("TYPE L 16", 504)
	for _, command := range []string{"TYPE L", "TYPE L 0", "TYPE L 256", "TYPE L +8", "TYPE L 8x", "TYPE L 8 8"} {
		step(command, 501)
	}
	if status := step("STAT", 211); !strings.Contains(status, "TYPE L 8") {
		t.Fatal("invalid or unsupported byte size changed the representation")
	}
	step("TYPE I", 200)
	step("QUIT", 221)
}

func TestFTPEscapedPathFraming(t *testing.T) {
	runtime, _ := lureRuntime(t)
	s, _ := startLures(t, runtime)
	open := func() (net.Conn, *textproto.Conn) {
		t.Helper()
		conn := dial(t, s.Addr("ftp"))
		client := textproto.NewConn(conn)
		t.Cleanup(func() { _ = client.Close() })
		if _, _, err := client.ReadResponse(220); err != nil {
			t.Fatal(err)
		}
		return conn, client
	}
	step := func(client *textproto.Conn, command string, code int) string {
		t.Helper()
		if err := client.PrintfLine("%s", command); err != nil {
			t.Fatal(err)
		}
		_, message, err := client.ReadResponse(code)
		if err != nil {
			t.Fatal(err)
		}
		return message
	}
	conn, client := open()
	step(client, "USER anonymous", 230)
	step(client, "CWD /public", 250)
	// RFC 2640 escapes a CR inside a pathname with NUL. A protected LF
	// remains pathname data rather than a new FTP command.
	for _, pathname := range []string{"/public/unavailable\r\x00\nname", "/public/unavailable\r\x00/..", "/public/unavailable\nname", "/public/unavailable\xff\xffname"} {
		send(t, conn, "CWD "+pathname+"\r\n")
		if _, _, err := client.ReadResponse(550); err != nil {
			t.Fatal(err)
		}
		step(client, "NOOP", 200)
		if pwd := step(client, "PWD", 257); !strings.Contains(pwd, `"/public"`) {
			t.Fatal("unavailable pathname changed session directory")
		}
	}
	prefix := "CWD /public/"
	send(t, conn, prefix+strings.Repeat("x", maxLine-len(prefix)-2)+"\r\n")
	if _, _, err := client.ReadResponse(550); err != nil {
		t.Fatal(err)
	}
	step(client, "NOOP", 200)
	pathBytes := maxLine - len(prefix) - 2
	escaped := strings.Repeat("\r\x00", pathBytes/2) + strings.Repeat("x", pathBytes%2)
	send(t, conn, prefix+escaped+"\r\n")
	if _, _, err := client.ReadResponse(550); err != nil {
		t.Fatal(err)
	}
	step(client, "NOOP", 200)
	send(t, conn, "NOOP\n")
	if _, _, err := client.ReadResponse(500); err != nil {
		t.Fatal(err)
	}
	expectClosed(t, conn)

	oversized, next := open()
	send(t, oversized, prefix+escaped+"x\r\n")
	if _, _, err := next.ReadResponse(500); err != nil {
		t.Fatal(err)
	}
	expectClosed(t, oversized)

	for _, malformed := range []string{"CWD /public/raw\rname\r\n", "CWD /public/raw\x00name\r\n", "NOOP\r\x00\r\n"} {
		badConn, bad := open()
		send(t, badConn, malformed)
		if _, _, err := bad.ReadResponse(500); err != nil {
			t.Fatal(err)
		}
		expectClosed(t, badConn)
	}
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
