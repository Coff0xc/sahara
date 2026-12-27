package lureproto

import (
	"slices"
	"strconv"
	"strings"
)

// All values are fixed synthetic data. No command can modify the catalog,
// echo a caller's arguments, consult another service or inspect local state.
// The key order is also the deterministic order used by the page cursor.
type redisEntry struct {
	name, kind string
	values     []string
	pairs      []redisPair
}
type redisPair struct{ key, value string }

var redisCatalog = [...]redisEntry{
	{name: "demo:priority", kind: "zset", pairs: []redisPair{{"job-023", "1"}, {"job-021", "2.5"}, {"job-024", "4"}}},
	{name: "demo:queue", kind: "list", values: []string{"job-021", "job-023", "job-024"}},
	{name: "demo:stations", kind: "set", values: []string{"press-01", "press-02", "press-03"}},
	{name: "demo:status", kind: "string", values: []string{"ready"}},
	{name: "demo:summary", kind: "hash", pairs: []redisPair{{"status", "ready"}, {"jobs", "3"}, {"capacity", "8"}, {"station", "press-01"}}},
	{name: "demo:version", kind: "string", values: []string{"2.0.0"}},
}

func redisFind(name string) redisEntry {
	for _, row := range redisCatalog {
		if name == row.name {
			return row
		}
	}
	return redisEntry{}
}

func redisInt(n int) string { return ":" + strconv.Itoa(n) + "\r\n" }
func redisFlag(value bool) string {
	if value {
		return ":1\r\n"
	}
	return ":0\r\n"
}
func redisNull(proto int) string {
	if proto == 3 {
		return "_\r\n"
	}
	return "$-1\r\n"
}
func redisScore(value string, proto int) string {
	if proto == 3 {
		return "," + value + "\r\n"
	}
	return bulk(value)
}

// Inputs here are already encoded values. A RESP3 map counts pairs.
func redisSequence(kind string, items []string) string {
	count := len(items)
	if kind == "%" {
		count /= 2
	}
	return kind + strconv.Itoa(count) + "\r\n" + strings.Join(items, "")
}

func (row redisEntry) field(key string) (string, bool) {
	for _, pair := range row.pairs {
		if key == pair.key {
			return pair.value, true
		}
	}
	return "", false
}

func (row redisEntry) readField(field string, proto int) string {
	value, ok := row.field(field)
	if !ok {
		return redisNull(proto)
	}
	if row.kind == "zset" {
		return redisScore(value, proto)
	}
	return bulk(value)
}

// Arity includes the verb. Empty kind permits any key type. Missing keys
// are handled separately from type errors, including empty RESP3 maps/sets.
var redisReads = map[string]struct {
	kind             string
	minArgs, maxArgs int
}{
	"SCAN": {"", 2, 8}, "TYPE": {"", 2, 2}, "TTL": {"", 2, 2}, "PTTL": {"", 2, 2},
	"EXISTS": {"", 2, maxRedisArgs}, "MGET": {"", 2, maxRedisArgs},
	"GET": {"string", 2, 2}, "STRLEN": {"string", 2, 2},
	"HLEN": {"hash", 2, 2}, "HEXISTS": {"hash", 3, 3}, "HGET": {"hash", 3, 3},
	"HMGET": {"hash", 3, maxRedisArgs}, "HGETALL": {"hash", 2, 2},
	"HKEYS": {"hash", 2, 2}, "HVALS": {"hash", 2, 2},
	"LLEN": {"list", 2, 2}, "LINDEX": {"list", 3, 3}, "LRANGE": {"list", 4, 4},
	"SCARD": {"set", 2, 2}, "SISMEMBER": {"set", 3, 3}, "SMEMBERS": {"set", 2, 2},
	"ZCARD": {"zset", 2, 2}, "ZSCORE": {"zset", 3, 3}, "ZRANGE": {"zset", 4, 5},
}

const (
	redisWrongType    = "-WRONGTYPE Operation against a key holding the wrong kind of value\r\n"
	redisIntegerError = "-ERR value is not an integer or out of range\r\n"
)

func redisRead(verb string, args []string, proto int) string {
	spec, ok := redisReads[verb]
	if !ok {
		return redisUnsupported
	}
	if len(args) < spec.minArgs || len(args) > spec.maxArgs {
		return redisArgs
	}
	if verb == "SCAN" {
		return redisScan(args)
	}
	row := redisFind(args[1])
	if row.kind != "" && spec.kind != "" && row.kind != spec.kind {
		return redisWrongType
	}
	var items []string
	switch verb {
	case "TYPE":
		if row.kind == "" {
			return "+none\r\n"
		}
		return "+" + row.kind + "\r\n"
	case "TTL", "PTTL":
		if row.kind == "" {
			return ":-2\r\n"
		}
		return ":-1\r\n"
	case "EXISTS":
		count := 0
		for _, key := range args[1:] {
			if redisFind(key).kind != "" {
				count++
			}
		}
		return redisInt(count)
	case "GET", "MGET":
		for _, key := range args[1:] {
			value := redisFind(key)
			if value.kind == "string" {
				items = append(items, bulk(value.values[0]))
			} else {
				items = append(items, redisNull(proto))
			}
		}
		if verb == "GET" {
			return items[0]
		}
	case "STRLEN":
		if row.kind == "" {
			return redisInt(0)
		}
		return redisInt(len(row.values[0]))
	case "HLEN", "ZCARD":
		return redisInt(len(row.pairs))
	case "LLEN", "SCARD":
		return redisInt(len(row.values))
	case "HEXISTS":
		_, found := row.field(args[2])
		return redisFlag(found)
	case "HGET", "ZSCORE":
		return row.readField(args[2], proto)
	case "HMGET":
		for _, name := range args[2:] {
			items = append(items, row.readField(name, proto))
		}
	case "HGETALL", "HKEYS", "HVALS":
		for _, pair := range row.pairs {
			if verb != "HVALS" {
				items = append(items, bulk(pair.key))
			}
			if verb != "HKEYS" {
				items = append(items, bulk(pair.value))
			}
		}
		if verb == "HGETALL" && proto == 3 {
			return redisSequence("%", items)
		}
	case "SISMEMBER":
		return redisFlag(slices.Contains(row.values, args[2]))
	case "SMEMBERS":
		for _, value := range row.values {
			items = append(items, bulk(value))
		}
		if proto == 3 {
			return redisSequence("~", items)
		}
	case "LINDEX":
		i, ok := redisIndex(args[2], len(row.values))
		if !ok {
			return redisIntegerError
		}
		if i < 0 || i >= int64(len(row.values)) {
			return redisNull(proto)
		}
		return bulk(row.values[i])
	case "LRANGE", "ZRANGE":
		return row.readRange(args[2:], proto)
	default:
		return redisUnsupported
	}
	return redisSequence("*", items)
}

func redisIndex(raw string, size int) (int64, bool) {
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || strconv.FormatInt(n, 10) != raw {
		return 0, false
	}
	if n < 0 {
		n += int64(size)
	}
	return n, true
}

func (row redisEntry) readRange(args []string, proto int) string {
	scores := len(args) == 3
	if scores && !strings.EqualFold(args[2], "WITHSCORES") {
		return redisArgs
	}
	size := len(row.values) + len(row.pairs)
	first, ok1 := redisIndex(args[0], size)
	last, ok2 := redisIndex(args[1], size)
	if !ok1 || !ok2 {
		return redisIntegerError
	}
	var items []string
	// Clamp before adding or iterating: even extreme int64 indexes require
	// at most one pass over the short fixed sequence.
	for i := max(first, 0); i <= min(last, int64(size)-1); i++ {
		if row.kind == "list" {
			items = append(items, bulk(row.values[i]))
			continue
		}
		pair := row.pairs[i]
		member := bulk(pair.key)
		if !scores {
			items = append(items, member)
			continue
		}
		score := redisScore(pair.value, proto)
		if proto == 3 {
			items = append(items, redisSequence("*", []string{member, score}))
		} else {
			items = append(items, member, score)
		}
	}
	return redisSequence("*", items)
}

// COUNT bounds the number of catalog slots examined, before filtering.
// A filtered page can be empty and still have a nonzero next cursor.
func redisScan(args []string) string {
	if len(args)%2 != 0 {
		return redisArgs
	}
	start, err := strconv.Atoi(args[1])
	if err != nil || strconv.Itoa(start) != args[1] || start < 0 || start >= len(redisCatalog) {
		return "-ERR invalid cursor\r\n"
	}
	count, kind, match := len(redisCatalog), "", "*"
	seen := make(map[string]bool, 3)
	for i := 2; i < len(args); i += 2 {
		key, value := strings.ToUpper(args[i]), args[i+1]
		if seen[key] {
			return redisArgs
		}
		seen[key] = true
		switch key {
		case "COUNT":
			count, err = strconv.Atoi(value)
			if err != nil || count < 1 || count > 16 || strconv.Itoa(count) != value {
				return redisArgs
			}
		case "TYPE":
			kind = strings.ToLower(value)
			switch kind {
			case "string", "hash", "list", "set", "zset":
			default:
				return redisArgs
			}
		case "MATCH":
			if strings.ContainsAny(strings.TrimSuffix(value, "*"), "*?[]\\") {
				return redisArgs
			}
			match = value
		default:
			return redisArgs
		}
	}
	end := min(start+count, len(redisCatalog))
	prefix, star := strings.CutSuffix(match, "*")
	var page []string
	for _, row := range redisCatalog[start:end] {
		if kind != "" && kind != row.kind {
			continue
		}
		if row.name == match || star && strings.HasPrefix(row.name, prefix) {
			page = append(page, bulk(row.name))
		}
	}
	if end == len(redisCatalog) {
		end = 0
	}
	return redisSequence("*", []string{bulk(strconv.Itoa(end)), redisSequence("*", page)})
}
