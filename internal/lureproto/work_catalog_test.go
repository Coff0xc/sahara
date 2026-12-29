package lureproto

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestWorkCatalogSharedViews(t *testing.T) {
	if catalogErr != nil {
		t.Fatal(catalogErr)
	}
	// Independently check both wire views against the approved fixture.
	session := mysqlSession{selected: true}
	jobs := readMySQLTable(t, session.query([]byte("SELECT * FROM jobs")), "jobs", []string{"job_id", "station", "priority", "status", "note"})
	stations := readMySQLTable(t, session.query([]byte("SELECT * FROM stations")), "stations", []string{"station", "capacity", "status"})
	if !reflect.DeepEqual(stations, [][]string{{"press-01", "3", "ready"}, {"press-02", "3", "ready"}, {"press-03", "2", "ready"}}) ||
		!reflect.DeepEqual(jobs, [][]string{{"job-021", "press-01", "2.5", "ready", "\x00"}, {"job-023", "press-02", "1.0", "ready", ""}, {"job-024", "press-03", "4.0", "queued", "shift-b"}}) {
		t.Fatalf("unexpected SQL view: %v / %v", jobs, stations)
	}
	checkRedisValue(t, 2, "HMGET demo:summary capacity jobs", "*2\n$1\n8\n$1\n3")
	checkRedisValue(t, 2, "LRANGE demo:queue 0 -1", "*3\n$7\njob-021\n$7\njob-023\n$7\njob-024")
	checkRedisValue(t, 2, "ZRANGE demo:priority 0 -1 WITHSCORES", "*6\n$7\njob-023\n$1\n1\n$7\njob-021\n$3\n2.5\n$7\njob-024\n$1\n4")
}

func TestWorkCatalogRecompilesAndRejectsBrokenLinks(t *testing.T) {
	stations := []workStation{{"alpha", 2, "ready"}, {"beta", 7, "ready"}}
	jobs := []workJob{{"a", "beta", 101, "queued", ""}, {"b", "alpha", 25, "ready", ""}, {"c", "alpha", 25, "ready", ""}}
	sql, redis, err := compileWorkCatalog(stations, jobs)
	if err != nil {
		t.Fatal(err)
	}
	if sql[0].rows[0][2] != "10.1" || !slices.Equal(redis[0].pairs, []redisPair{{"b", "2.5"}, {"c", "2.5"}, {"a", "10.1"}}) ||
		!slices.Equal(redis[1].values, []string{"a", "b", "c"}) || !slices.Equal(redis[2].values, []string{"alpha", "beta"}) {
		t.Fatal("priority, queue, or station view did not follow the fixture")
	}
	if capacity, ok := redis[4].field("capacity"); !ok || capacity != "9" {
		t.Fatalf("expected recomputed capacity 9, got %q", capacity)
	}
	for _, tc := range []struct {
		name     string
		stations []workStation
		jobs     []workJob
	}{
		{"removed station", stations[:1], jobs},
		{"duplicate station", []workStation{stations[0], stations[0]}, jobs[1:]},
		{"duplicate job", stations, []workJob{jobs[0], jobs[0]}},
		{"negative capacity", []workStation{{"beta", -1, "ready"}}, jobs[:1]},
		{"nonrepresentable priority", stations, []workJob{{"a", "beta", 10000, "queued", ""}}},
		{"oversize note", stations, []workJob{{"a", "beta", 10, "queued", strings.Repeat("x", 65)}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tables, keys, err := compileWorkCatalog(tc.stations, tc.jobs); err == nil || tables != nil || keys != nil {
				t.Fatalf("invalid data produced a partial view: %v, %v, %v", tables, keys, err)
			}
		})
	}
}
