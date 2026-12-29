package lureproto

import (
	"cmp"
	"errors"
	"slices"
	"strconv"
	"strings"
)

// Both protocol views are built once from a local, read-only fixture. Changes
// to the fixture must pass preflight before either listener can be started.
type workStation struct {
	id       string
	capacity int32
	status   string
}

type workJob struct {
	id, station    string
	priorityTenths int
	status, note   string
}

func (j workJob) priorityDecimal() string {
	return strconv.Itoa(j.priorityTenths/10) + "." + strconv.Itoa(j.priorityTenths%10)
}

var mysqlCatalog, redisCatalog, catalogErr = compileWorkCatalog(
	[]workStation{
		{"press-01", 3, "ready"},
		{"press-02", 3, "ready"},
		{"press-03", 2, "ready"},
	},
	[]workJob{
		{"job-021", "press-01", 25, "ready", mysqlNull},
		{"job-023", "press-02", 10, "ready", ""},
		{"job-024", "press-03", 40, "queued", "shift-b"},
	},
)

func compileWorkCatalog(stations []workStation, jobs []workJob) ([]mysqlTable, []redisEntry, error) {
	if len(stations) == 0 || len(stations) > 6 || len(jobs) > 6 {
		return nil, nil, errors.New("work catalog exceeds table limits or lacks a station")
	}
	var capacity int64
	var stationIDs, queue []string
	var stationRows, jobRows [][]string
	for i, s := range stations {
		if s.id == "" || s.status == "" || s.capacity <= 0 || i > 0 && stations[i-1].id >= s.id {
			return nil, nil, errors.New("invalid station or unordered station key")
		}
		stationIDs = append(stationIDs, s.id)
		stationRows = append(stationRows, []string{s.id, strconv.FormatInt(int64(s.capacity), 10), s.status})
		capacity += int64(s.capacity)
	}
	for i, j := range jobs {
		if j.id == "" || j.status == "" || j.priorityTenths < 0 || j.priorityTenths > 9999 || i > 0 && jobs[i-1].id >= j.id {
			return nil, nil, errors.New("invalid job or unordered job key")
		}
		if !slices.Contains(stationIDs, j.station) {
			return nil, nil, errors.New("job references an unknown station")
		}
		// Preserve the SQL decimal scale and emit the equivalent compact RESP score.
		jobRows = append(jobRows, []string{j.id, j.station, j.priorityDecimal(), j.status, j.note})
		queue = append(queue, j.id)
	}
	// Equal scores retain primary-key order.
	ranked := slices.Clone(jobs)
	slices.SortStableFunc(ranked, func(a, b workJob) int { return cmp.Compare(a.priorityTenths, b.priorityTenths) })
	var priorities []redisPair
	for _, j := range ranked {
		priorities = append(priorities, redisPair{j.id, strings.TrimSuffix(j.priorityDecimal(), ".0")})
	}
	tables := mysqlViews(jobRows, stationRows)
	for _, table := range tables {
		if mysqlResult(table.name, table.columns, table.rows) == nil {
			return nil, nil, errors.New("work catalog exceeds response limits")
		}
	}
	primary := stations[0]
	return tables, []redisEntry{
		{name: "demo:priority", kind: "zset", pairs: priorities},
		{name: "demo:queue", kind: "list", values: queue},
		{name: "demo:stations", kind: "set", values: stationIDs},
		{name: "demo:status", kind: "string", values: []string{primary.status}},
		{name: "demo:summary", kind: "hash", pairs: []redisPair{
			{"status", primary.status}, {"jobs", strconv.Itoa(len(jobs))},
			{"capacity", strconv.FormatInt(capacity, 10)}, {"station", primary.id},
		}},
		{name: "demo:version", kind: "string", values: []string{"2.0.0"}},
	}, nil
}
