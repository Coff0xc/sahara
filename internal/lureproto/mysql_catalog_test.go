package lureproto

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"net"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/evidence"
)

// Parse the fixture's actual wire bytes without using the production encoder.
func readMySQLTable(t *testing.T, wire []byte, table string, want []string) [][]string {
	t.Helper()
	if len(wire) > 2048 {
		t.Fatal("result exceeded response budget")
	}
	var seq byte
	packet := func() []byte {
		t.Helper()
		seq++
		if len(wire) < 5 || wire[3] != seq || wire[2] != 0 {
			t.Fatal("unexpected text protocol packet sequence")
		}
		n := int(binary.LittleEndian.Uint16(wire[:2]))
		if n == 0 || n+4 > len(wire) {
			t.Fatal("invalid text protocol packet size")
		}
		payload := wire[4 : 4+n]
		wire = wire[4+n:]
		return payload
	}
	read := func(row *[]byte) string {
		t.Helper()
		body := *row
		if len(body) == 0 {
			t.Fatal("missing field")
		}
		n := int(body[0])
		if n == 0xfb {
			*row = body[1:]
			return "\x00"
		}
		if n > 64 || len(body) < n+1 {
			t.Fatal("invalid short field")
		}
		*row = body[n+1:]
		return string(body[1 : n+1])
	}
	if first := packet(); !bytes.Equal(first, []byte{byte(len(want))}) {
		t.Fatal("wrong number of columns")
	}
	for _, name := range want {
		metadata := packet()
		schema, origin := "", ""
		if table != "" {
			schema, origin = "demo", name
		}
		for _, v := range []string{"def", schema, table, table, name, origin} {
			if got := read(&metadata); got != v {
				t.Fatal("wrong column definition")
			}
		}
		if len(metadata) != 13 || metadata[0] != 12 || metadata[11] != 0 || metadata[12] != 0 {
			t.Fatal("invalid fixed column fields")
		}
	}
	eof := []byte{0xfe, 0, 0, 2, 0}
	if !bytes.Equal(packet(), eof) {
		t.Fatal("missing end of column metadata")
	}
	var rows [][]string
	for {
		payload := packet()
		if bytes.Equal(payload, eof) {
			break
		}
		var row []string
		for range want {
			row = append(row, read(&payload))
		}
		if len(payload) > 0 || len(rows) >= 6 {
			t.Fatal("unexpected result size")
		}
		rows = append(rows, row)
	}
	if len(wire) > 0 {
		t.Fatal("unexpected trailing result set")
	}
	return rows
}

func TestMySQLCatalogResults(t *testing.T) {
	var c mysqlSession
	got := func(sql, table string, names ...string) [][]string {
		t.Helper()
		return readMySQLTable(t, c.query([]byte(sql)), table, names)
	}
	if !reflect.DeepEqual(got("SHOW TABLES FROM demo", "", "Tables_in_demo"), [][]string{{"jobs"}, {"stations"}}) || c.selected {
		t.Fatal("wrong catalog or automatic schema change")
	}
	columns := []string{"Field", "Type", "Null", "Key", "Default", "Extra"}
	desc := got("DESCRIBE demo.jobs", "", columns...)
	if len(desc) != 5 || !slices.Equal(desc[0], []string{"job_id", "varchar(64)", "NO", "PRI", "\x00", ""}) ||
		!slices.Equal(desc[2], []string{"priority", "decimal(4,1)", "NO", "", "\x00", ""}) ||
		!slices.Equal(desc[4], []string{"note", "varchar(64)", "YES", "", "\x00", ""}) ||
		!reflect.DeepEqual(desc, got("SHOW COLUMNS FROM jobs FROM demo", "", columns...)) {
		t.Fatal("DESCRIBE and SHOW COLUMNS disagree")
	}
	if !bytes.Equal(c.query([]byte("USE `demo`")), mysqlOK(1)) || !c.selected {
		t.Fatal("could not select demo")
	}
	if !reflect.DeepEqual(desc, got("desc `jobs`", "", columns...)) {
		t.Fatal("selected catalog differs")
	}
	headings := []string{"job_id", "station", "priority", "status", "note"}
	first := got(" SeLeCt * from `demo`.`jobs` ORDER BY `job_id` ASC LIMIT 2; ", "jobs", headings...)
	second := got("SELECT * FROM jobs LIMIT 2 OFFSET 2", "jobs", headings...)
	if len(first) != 2 || len(second) != 1 || first[0][4] != "\x00" || first[1][4] != "" || second[0][4] != "shift-b" {
		t.Fatal("SQL NULL, empty value or last job differs")
	}
	all := got("SELECT * FROM jobs", "jobs", headings...)
	if !reflect.DeepEqual(append(first, second...), all) || !reflect.DeepEqual(second, got("SELECT * FROM jobs LIMIT 2, 1000", "jobs", headings...)) {
		t.Fatal("inconsistent page order")
	}
	for _, query := range []string{"SELECT * FROM jobs LIMIT 0", "SELECT * FROM jobs LIMIT 1 OFFSET 1000"} {
		if len(got(query, "jobs", headings...)) != 0 {
			t.Fatal("expected metadata with no rows")
		}
	}
	stations := got("SELECT * FROM stations ORDER BY station", "stations", "station", "capacity", "status")
	if len(stations) != 3 || got("SELECT COUNT(*) FROM demo.stations", "", "COUNT(*)")[0][0] != "3" {
		t.Fatal("unexpected station count")
	}
	total := 0
	queue := redisFind("demo:queue").values
	names := redisFind("demo:stations").values
	if len(queue) != len(all) || len(names) != len(stations) {
		t.Fatal("synthetic catalog sizes disagree")
	}
	for i, station := range stations {
		priority, ok := redisFind("demo:priority").field(all[i][0])
		capacity, err := strconv.Atoi(station[1])
		if !ok || priority != strings.TrimSuffix(all[i][2], ".0") || err != nil ||
			station[0] != all[i][1] || station[0] != names[i] || all[i][0] != queue[i] {
			t.Fatal("synthetic queues disagree")
		}
		total += capacity
	}
	if capacity, ok := redisFind("demo:summary").field("capacity"); !ok || strconv.Itoa(total) != capacity {
		t.Fatal("synthetic station capacity differs")
	}
}

func TestMySQLCatalogBounds(t *testing.T) {
	c := mysqlSession{selected: true}
	if c.command(nil) != nil || !c.selected {
		t.Fatal("empty command exceeded the parser contract")
	}
	for _, q := range []string{
		"USE other", "SHOW TABLES FROM other", "DESC demo.unknown", "SHOW COLUMNS FROM demo.jobs FROM demo",
		"SELECT * FROM jobs ORDER BY other", "SELECT * FROM jobs LIMIT 1001", "SELECT * FROM jobs LIMIT 1 OFFSET 1001",
		"SELECT * FROM jobs LIMIT -1", "SELECT * FROM jobs LIMIT 1.0", "SELECT * FROM jobs LIMIT 1,1,1",
		"SELECT * FROM jobs LIMIT 0 2", "SELECT * FROM jobs LIMIT 1 OFFSET 0 extra", "SELECT COUNT(*) FROM jobs LIMIT 1",
		"SELECT * FROM jobs; SELECT 1", "SELECT * FROM jobs\x00", "SELECT 1" + strings.Repeat(" ", 505),
	} {
		if reply := c.query([]byte(q)); reply != nil || !c.selected {
			t.Fatal("unsupported input matched a read or changed the session")
		}
	}
	full := strings.Repeat("x", 64)
	cols := slices.Repeat([]mysqlColumn{{"x", mysqlText, mysqlNotNull}}, 6)
	rows := slices.Repeat([][]string{{full, full, full, full, full, full}}, 6)
	if mysqlResult("demo", cols, rows) != nil || mysqlResult("", cols[:1], [][]string{{mysqlNull}}) != nil ||
		mysqlResult("", cols[:1], [][]string{{full + "x"}}) != nil || mysqlResult("", cols, [][]string{{full}}) != nil ||
		mysqlResult("", nil, nil) != nil || mysqlResult("", cols, append(rows, rows[0])) != nil {
		t.Fatal("invalid or oversized result encoded")
	}
}

func mysqlFixtureGreeting(selected, plugin bool) []byte {
	flags := uint32(0x8201)
	payload := make([]byte, 32)
	payload = append(payload, "demo\x00\x00"...)
	if selected {
		flags |= 0x0008
		payload = append(payload, "demo\x00"...)
	}
	if plugin {
		flags |= 0x80000
		payload = append(payload, "mysql_native_password\x00"...)
	}
	binary.LittleEndian.PutUint32(payload, flags)
	return mysqlPacket(1, payload)
}

func TestMySQLCatalogGreeting(t *testing.T) {
	for _, selected := range []bool{true, false} {
		for _, plugin := range []bool{true, false} {
			var c mysqlSession
			packet := mysqlFixtureGreeting(selected, plugin)
			r := bytes.NewReader(packet)
			if ok, err := c.guest(r); err != nil || !ok || c.selected != selected || r.Len() != 0 {
				t.Fatal("valid empty demo greeting rejected")
			}
			// Only the fixed fields may be consumed when the declared
			// schema capability and packet length disagree.
			packet[4] ^= 0x08
			r = bytes.NewReader(packet)
			if ok, err := c.guest(r); err != nil || ok || r.Len() != len(packet)-36 {
				t.Fatal("unexpected greeting shape accepted or variable fields read")
			}
		}
	}
	foreign := mysqlFixtureGreeting(true, false)
	copy(foreign[len(foreign)-5:], "test")
	if ok, err := new(mysqlSession).guest(bytes.NewReader(foreign)); err != nil || ok {
		t.Fatal("unexpected schema admitted")
	}
}

func TestMySQLCatalogConnection(t *testing.T) {
	rt, db := lureRuntime(t)
	s, _ := startLures(t, rt)
	demo := func(selected bool) net.Conn {
		t.Helper()
		conn := dial(t, s.Addr("mysql"))
		t.Cleanup(func() { _ = conn.Close() })
		expectBytes(t, conn, string(mysqlHandshake()))
		send(t, conn, string(mysqlFixtureGreeting(selected, true)))
		expectBytes(t, conn, string(mysqlOK(2)))
		return conn
	}
	step := func(conn net.Conn, body string, want []byte) {
		t.Helper()
		send(t, conn, string(mysqlPacket(0, []byte(body))))
		expectBytes(t, conn, string(want))
	}
	a, b := demo(false), demo(true)
	const current = "\x03SELECT DATABASE()"
	known := mysqlScalar("DATABASE()", mysqlText, "demo")
	step(a, current, mysqlScalar("DATABASE()", mysqlText, mysqlNull))
	step(b, current, known)
	step(a, "\x03SHOW TABLES", mysqlError(1, 1046, "3D000", "No database selected"))
	step(a, "\x02demo", mysqlOK(1))
	step(a, "\x02other", mysqlError(1, 1049, "42000", "Unknown database"))
	step(a, "\x1f", mysqlOK(1))
	step(a, current, known)
	step(a, "\x03SELECT * FROM jobs LIMIT 1", mysqlResult("jobs", mysqlCatalog[0].columns, mysqlCatalog[0].rows[:1]))
	step(b, "\x03SELECT COUNT(*) FROM jobs", mysqlScalar("COUNT(*)", mysqlBigInt, "3"))
	send(t, b, string(mysqlPacket(0, []byte{1})))
	expectClosed(t, b)
	for i := 7; i < maxCommands; i++ {
		step(a, "\x1f", mysqlOK(1))
	}
	expectClosed(t, a)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	p := s.Stats()["mysql"]
	if p.Accepted != 2 || p.Refused != 2 || p.Limited != 1 || p.Active != 0 || p.Commands != maxCommands+3 ||
		p.Recorded != 2 || p.RecordErrors+p.Queued != 0 {
		t.Fatalf("unexpected MySQL counters %+v", p)
	}
	rows, err := db.DB.Query("SELECT sealed FROM event_evidence")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var sealed string
		if rows.Scan(&sealed) != nil {
			t.Fatal("guest evidence unavailable")
		}
		captured, err := evidence.Open(rt.Config.EvidenceKey, sealed)
		if err != nil || captured.Summary != "mysql login" ||
			captured.InputSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte("mysql login auth=anonymous"))) {
			t.Fatal("guest evidence contained more than a fixed login result")
		}
		n++
	}
	if rows.Err() != nil || n != 2 {
		t.Fatal("unexpected query evidence")
	}
}
