package lureproto

import (
	"bufio"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/scenario"
)

const (
	redisOK          = "+OK\r\n"
	redisArgs        = "-ERR invalid arguments\r\n"
	redisUnsupported = "-ERR unsupported read-only operation\r\n"
	maxRedisArgs     = 16
	maxRedisReply    = 2 << 10
)

func (c *session) serveRedis() error {
	reader := bufio.NewReaderSize(c.conn, maxLine)
	proto := 2
	loginSeen := false
	for c.commands < maxCommands {
		args, err := readRESP(reader)
		if err != nil {
			return c.malformed(err, "-ERR invalid request frame\r\n")
		}
		if err = c.command(); err != nil {
			return err
		}
		verb := strings.ToUpper(args[0])
		response := redisUnsupported
		done := false
		switch verb {
		case "PING":
			if len(args) == 1 {
				response = "+PONG\r\n"
			} else {
				response = redisArgs
			}
		case "QUIT":
			if len(args) == 1 {
				response, done = redisOK, true
			} else {
				response = redisArgs
			}
		case "AUTH":
			// Keep the pre-existing synthetic marker match. No authentication
			// challenge is sent, and a match grants no additional privileges.
			if loginSeen || (len(args) != 2 && len(args) != 3) {
				response, done = redisArgs, true
				break
			}
			loginSeen = true
			candidate := args[len(args)-1]
			var match scenario.Match
			ok := false
			if scenario.ValidSyntheticKey(candidate) {
				match, ok = scenario.MatchToken(c.server.Runtime.Credentials, []byte(candidate), time.Now().UTC())
			}
			if ok {
				c.recordLogin("planted", match)
				response = redisOK
			} else {
				c.recordLogin("unmatched", scenario.Match{})
				response, done = "-ERR authentication unavailable\r\n", true
			}
		case "HELLO":
			if len(args) != 1 && len(args) != 2 {
				response = redisArgs
				break
			}
			if len(args) == 2 {
				if args[1] != "2" && args[1] != "3" {
					response = "-NOPROTO unsupported protocol version\r\n"
					break
				}
				proto = int(args[1][0] - '0')
			}
			response = redisHello(proto)
		case "CLIENT":
			// Acknowledge library metadata without retaining client details.
			if len(args) == 4 && strings.EqualFold(args[1], "SETINFO") &&
				(strings.EqualFold(args[2], "LIB-NAME") || strings.EqualFold(args[2], "LIB-VER")) {
				response = redisOK
			}
		case "INFO":
			if len(args) == 1 || (len(args) == 2 && strings.EqualFold(args[1], "server")) {
				response = bulk("# Server\r\nredis_version:7.2.0\r\nredis_mode:standalone\r\n")
			}
		case "SELECT":
			if len(args) == 2 && args[1] == "0" {
				response = redisOK
			} else {
				response = "-ERR DB index out of range\r\n"
			}
		case "DBSIZE":
			if len(args) == 1 {
				response = redisInt(len(redisCatalog))
			} else {
				response = redisArgs
			}
		default:
			response = redisRead(verb, args, proto)
		}
		if len(response) > maxRedisReply {
			return errLimit
		}
		if response[0] == '-' {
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

func bulk(s string) string {
	return "$" + strconv.Itoa(len(s)) + "\r\n" + s + "\r\n"
}

func redisHello(proto int) string {
	prefix := "*14\r\n"
	if proto == 3 {
		prefix = "%7\r\n"
	}
	return prefix + bulk("server") + bulk("redis") + bulk("version") + bulk("7.2.0") +
		bulk("proto") + ":" + strconv.Itoa(proto) + "\r\n" + bulk("id") + ":1\r\n" +
		bulk("mode") + bulk("standalone") + bulk("role") + bulk("master") + bulk("modules") + "*0\r\n"
}

func readRESP(reader *bufio.Reader) ([]string, error) {
	line, err := readLine(reader)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(line, "*") {
		args := strings.Fields(line)
		if len(args) == 0 || len(args) > maxRedisArgs {
			return nil, errMalformed
		}
		return args, nil
	}
	count, err := strconv.Atoi(line[1:])
	if err != nil || count < 1 || count > maxRedisArgs {
		return nil, errMalformed
	}
	total := len(line) + 2
	args := make([]string, 0, count)
	for range count {
		line, err = readLine(reader)
		if err == io.EOF {
			return nil, io.ErrUnexpectedEOF
		}
		if err != nil {
			return nil, err
		}
		if !strings.HasPrefix(line, "$") {
			return nil, errMalformed
		}
		size, err := strconv.Atoi(line[1:])
		if err != nil || size < 0 || size > maxLine {
			return nil, errMalformed
		}
		total += len(line) + 2 + size + 2
		if total > maxCommand {
			return nil, errMalformed
		}
		buf := make([]byte, size+2)
		if _, err = io.ReadFull(reader, buf); err != nil {
			if err == io.EOF {
				return nil, io.ErrUnexpectedEOF
			}
			return nil, err
		}
		if buf[size] != '\r' || buf[size+1] != '\n' {
			return nil, errMalformed
		}
		args = append(args, string(buf[:size]))
	}
	return args, nil
}
