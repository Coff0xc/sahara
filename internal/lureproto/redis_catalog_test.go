package lureproto

import (
	"bufio"
	"errors"
	"strconv"
	"strings"
	"testing"
)

func checkRedisValue(t *testing.T, proto int, command, want string) {
	t.Helper()
	args := strings.Fields(command)
	response := redisRead(strings.ToUpper(args[0]), args, proto)
	if response != strings.ReplaceAll(want+"\n", "\n", "\r\n") || len(response) > maxRedisReply {
		t.Fatalf("unexpected RESP%d value for %s", proto, args[0])
	}
}

func TestRedisCatalogValues(t *testing.T) {
	if len(redisCatalog) != 6 || redisFind("demo:status").kind != "string" {
		t.Fatal("unexpected fixture")
	}
	for _, proto := range []int{2, 3} {
		null := "$-1"
		mapHeader := "*8"
		setHeader := "*3"
		score := "$3\n2.5"
		if proto == 3 {
			null, mapHeader, setHeader, score = "_", "%4", "~3", ",2.5"
		}
		for _, tc := range [][2]string{
			{"TYPE demo:summary", "+hash"},
			{"TYPE demo:queue", "+list"},
			{"TYPE demo:stations", "+set"},
			{"TYPE demo:priority", "+zset"},
			{"TYPE DEMO:STATUS", "+none"},
			{"TTL demo:queue", ":-1"},
			{"PTTL absent", ":-2"},
			{"EXISTS demo:priority absent demo:priority demo:status", ":3"},
			{"STRLEN demo:status", ":5"},
			{"STRLEN absent", ":0"},
			{"MGET demo:version absent demo:queue demo:status", "*4\n$5\n2.0.0\n" + null + "\n" + null + "\n$5\nready"},
			{"HGET demo:summary jobs", "$1\n3"},
			{"HGET demo:summary JOBS", null},
			{"HEXISTS demo:summary capacity", ":1"},
			{"HEXISTS absent capacity", ":0"},
			{"HLEN demo:summary", ":4"},
			{"HGETALL demo:summary", mapHeader + "\n$6\nstatus\n$5\nready\n$4\njobs\n$1\n3\n$8\ncapacity\n$1\n8\n$7\nstation\n$8\npress-01"},
			{"HGETALL absent", mapHeader[:1] + "0"},
			{"HMGET demo:summary jobs none jobs", "*3\n$1\n3\n" + null + "\n$1\n3"},
			{"HMGET absent jobs jobs", "*2\n" + null + "\n" + null},
			{"HKEYS demo:summary", "*4\n$6\nstatus\n$4\njobs\n$8\ncapacity\n$7\nstation"},
			{"HVALS demo:summary", "*4\n$5\nready\n$1\n3\n$1\n8\n$8\npress-01"},
			{"SCARD demo:stations", ":3"},
			{"SISMEMBER demo:stations press-02", ":1"},
			{"SISMEMBER demo:stations other", ":0"},
			{"SMEMBERS demo:stations", setHeader + "\n$8\npress-01\n$8\npress-02\n$8\npress-03"},
			{"SMEMBERS absent", setHeader[:1] + "0"},
			{"LLEN demo:queue", ":3"},
			{"LINDEX demo:queue -2", "$7\njob-023"},
			{"LINDEX demo:queue -4", null},
			{"LINDEX absent 0", null},
			{"LRANGE absent 0 -1", "*0"},
			{"LRANGE demo:queue -2 99", "*2\n$7\njob-023\n$7\njob-024"},
			{"LRANGE demo:queue 0 -4", "*0"},
			{"LRANGE demo:queue 2 1", "*0"},
			{"LRANGE demo:queue -9223372036854775808 9223372036854775807", "*3\n$7\njob-021\n$7\njob-023\n$7\njob-024"},
			{"ZCARD demo:priority", ":3"},
			{"ZSCORE demo:priority job-021", score},
			{"ZSCORE demo:priority absent", null},
			{"ZRANGE demo:priority 0 -2", "*2\n$7\njob-023\n$7\njob-021"},
			{"ZRANGE absent 0 1 WITHSCORES", "*0"},
		} {
			checkRedisValue(t, proto, tc[0], tc[1])
		}
	}
	checkRedisValue(t, 2, "ZRANGE demo:priority 0 1 WITHSCORES", "*4\n$7\njob-023\n$1\n1\n$7\njob-021\n$3\n2.5")
	checkRedisValue(t, 3, "zrange demo:priority 0 1 withscores", "*2\n*2\n$7\njob-023\n,1\n*2\n$7\njob-021\n,2.5")
}

func TestRedisCatalogPagesAndBounds(t *testing.T) {
	for _, proto := range []int{2, 3} {
		for _, tc := range [][2]string{
			{"SCAN 0 COUNT 2", "*2\n$1\n2\n*2\n$13\ndemo:priority\n$10\ndemo:queue"},
			{"SCAN 2 COUNT 2", "*2\n$1\n4\n*2\n$13\ndemo:stations\n$11\ndemo:status"},
			{"SCAN 4 COUNT 2", "*2\n$1\n0\n*2\n$12\ndemo:summary\n$12\ndemo:version"},
			{"SCAN 0 count 2 type hash", "*2\n$1\n2\n*0"},
			{"SCAN 2 TYPE string MATCH demo:st* COUNT 3", "*2\n$1\n5\n*1\n$11\ndemo:status"},
			{"SCAN 0 MATCH demo:queue", "*2\n$1\n0\n*1\n$10\ndemo:queue"},
			{"SCAN 0 MATCH unused:*", "*2\n$1\n0\n*0"},
			{"SCAN 5 COUNT 16", "*2\n$1\n0\n*1\n$12\ndemo:version"},
		} {
			checkRedisValue(t, proto, tc[0], tc[1])
		}
		for _, bad := range []string{
			"SCAN -1", "SCAN 6", "SCAN 0 COUNT -1", "SCAN 0 COUNT 17", "SCAN 0 COUNT 0",
			"SCAN 0 COUNT 1 count 2", "SCAN 0 TYPE hash TYPE list", "SCAN 0 MATCH demo:*?", "SCAN 0 MATCH demo:**",
			"SCAN 0 TYPE unknown", "SCAN 0 COUNT", "SCAN 0 OTHER n", "SCAN 9223372036854775808",
			"LRANGE demo:queue 0 9223372036854775808", "LINDEX demo:queue -9223372036854775809",
			"ZRANGE demo:priority 0 -1 BYSCORE", "HMGET demo:summary", "MGET", "GET demo:queue extra",
		} {
			args := strings.Fields(bad)
			if reply := redisRead(args[0], args, proto); !strings.HasPrefix(reply, "-ERR ") {
				t.Fatalf("expected bounded error for %s", args[0])
			}
		}
		for _, bad := range []string{
			"GET demo:queue", "HGET demo:queue jobs", "HMGET demo:status jobs", "LLEN demo:summary",
			"SMEMBERS demo:priority", "ZCARD demo:stations", "LRANGE demo:status 0 1",
		} {
			args := strings.Fields(bad)
			if redisRead(args[0], args, proto) != redisWrongType {
				t.Fatalf("missing type error for %s", args[0])
			}
		}
		for verb, spec := range redisReads {
			// Verify rejection on both sides of every command's arity and
			// the size bound even when all fields or keys are repeated.
			for _, n := range []int{spec.minArgs - 1, spec.maxArgs + 1} {
				args := make([]string, n)
				args[0] = verb
				if redisRead(verb, args, proto) != redisArgs {
					t.Fatalf("invalid arity accepted for %s", verb)
				}
			}
		}
		for _, command := range []string{"SCAN 0", "MGET" + strings.Repeat(" demo:status", 15), "HMGET demo:summary" + strings.Repeat(" station", 14),
			"LRANGE demo:queue 0 -1", "SMEMBERS demo:stations", "ZRANGE demo:priority 0 -1 WITHSCORES", "HGETALL demo:summary"} {
			args := strings.Fields(command)
			reply := redisRead(args[0], args, proto)
			if reply == "" || reply[0] == '-' || len(reply) > maxRedisReply {
				t.Fatalf("invalid maximum reply for %s", args[0])
			}
		}
	}
}

func TestRedisCatalogConnection(t *testing.T) {
	runtime, db := lureRuntime(t)
	server, done := startLures(t, runtime)
	conn := dial(t, server.Addr("redis"))
	defer conn.Close()
	// An unknown version, wrong type and invalid page each leave the
	// negotiated wire format and the same connection usable.
	send(t, conn, "HELLO 3\r\nCLIENT SETINFO LIB-NAME ephemeral-fixture\r\nHELLO 4\r\n"+
		"GET demo:queue\r\nHGET demo:summary absent-field\r\nSCAN 0 COUNT 0\r\n"+
		"LINDEX demo:queue 0\r\nHELLO 2\r\nGET absent\r\nPING\r\nQUIT\r\n")
	expectBytes(t, conn, redisHello(3)+redisOK+"-NOPROTO unsupported protocol version\r\n"+
		redisWrongType+"_\r\n"+redisArgs+"$7\r\njob-021\r\n"+redisHello(2)+"$-1\r\n+PONG\r\n"+redisOK)
	expectClosed(t, conn)

	other := dial(t, server.Addr("redis"))
	defer other.Close()
	request := "MGET" + strings.Repeat(" demo:status", maxRedisArgs-1) + "\r\n"
	response := "*15\r\n" + strings.Repeat("$5\r\nready\r\n", maxRedisArgs-1)
	send(t, other, strings.Repeat(request, maxCommands))
	expectBytes(t, other, strings.Repeat(response, maxCommands))
	expectClosed(t, other)
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	<-done
	p := server.Stats()["redis"]
	if p.Accepted != 2 || p.Commands != 11+maxCommands || p.Refused != 3 || p.Limited != 1 || p.Malformed != 0 || p.Recorded+p.Queued+p.RecordErrors != 0 {
		t.Fatal("unexpected Redis accounting", p)
	}
	var n int
	if db.DB.QueryRow("SELECT count(*) FROM events").Scan(&n) != nil || n != 0 {
		t.Fatal("read-only fixture created login records")
	}

	for _, raw := range []string{"*" + strconv.Itoa(maxRedisArgs+1) + "\r\n", "MGET" + strings.Repeat(" a", maxRedisArgs) + "\r\n"} {
		if _, err := readRESP(bufio.NewReaderSize(strings.NewReader(raw), maxLine)); !errors.Is(err, errMalformed) {
			t.Fatal("argument bound not enforced")
		}
	}
}
