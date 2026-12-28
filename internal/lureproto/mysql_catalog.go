package lureproto

import (
	"bytes"
	"strconv"
	"strings"
)

// A connection can select exactly one in-memory catalog. Its only mutable
// state is the selection. Rows are constant and shared only for reading.
type mysqlSession struct{ selected bool }

var mysqlCatalog = [...]mysqlTable{
	{
		name: "jobs",
		columns: []mysqlColumn{
			{"job_id", mysqlText, mysqlPrimary | mysqlNotNull},
			{"station", mysqlText, mysqlNotNull},
			{"priority", mysqlDecimal, mysqlNotNull},
			{"status", mysqlText, mysqlNotNull},
			{"note", mysqlText, 0},
		},
		rows: [][]string{
			{"job-021", "press-01", "2.5", "ready", mysqlNull},
			{"job-023", "press-02", "1.0", "ready", ""},
			{"job-024", "press-03", "4.0", "queued", "shift-b"},
		},
	},
	{
		name: "stations",
		columns: []mysqlColumn{
			{"station", mysqlText, mysqlPrimary | mysqlNotNull},
			{"capacity", mysqlInt, mysqlNotNull},
			{"status", mysqlText, mysqlNotNull},
		},
		rows: [][]string{
			{"press-01", "3", "ready"}, {"press-02", "3", "ready"}, {"press-03", "2", "ready"},
		},
	},
}

func (s *mysqlSession) command(body []byte) []byte {
	if len(body) == 0 {
		return nil
	}
	switch body[0] {
	case 0x02: // COM_INIT_DB
		if !bytes.Equal(body[1:], []byte("demo")) {
			return mysqlError(1, 1049, "42000", "Unknown database")
		}
		s.selected = true
		return mysqlOK(1)
	case 0x03: // COM_QUERY
		return s.query(body[1:])
	case 0x0e, 0x1f: // COM_PING, COM_RESET_CONNECTION
		// No transaction, temporary objects or statement handles to reset.
		// The selected schema and the outer connection budget are unchanged.
		if len(body) == 1 {
			return mysqlOK(1)
		}
	}
	return nil
}

func mysqlName(input, name string) bool {
	return input == name || input == "`"+name+"`"
}

func mysqlNoDatabase() []byte {
	return mysqlError(1, 1046, "3D000", "No database selected")
}

// Match only complete, predefined forms. Unsupported input never becomes
// an identifier, result value, error string or statement to execute.
func (s *mysqlSession) query(raw []byte) []byte {
	if len(raw) > 512 {
		return nil
	}
	for _, c := range raw {
		if c >= 127 || c < 32 && c != '\t' && c != '\n' && c != '\r' {
			return nil
		}
	}
	query := strings.TrimSuffix(strings.TrimSpace(string(raw)), ";")
	parts := strings.Fields(strings.ToLower(query))
	if len(parts) < 2 || len(parts) > 12 {
		return nil
	}
	switch strings.Join(parts, " ") {
	case "select 1":
		return mysqlScalar("1", mysqlText, "1")
	case "select version()":
		return mysqlScalar("VERSION()", mysqlText, mysqlVersion)
	case "select database()":
		if !s.selected {
			return mysqlScalar("DATABASE()", mysqlText, mysqlNull)
		}
		return mysqlScalar("DATABASE()", mysqlText, "demo")
	case "show databases":
		return mysqlScalar("Database", mysqlText, "demo")
	}
	var tableName string
	selected := s.selected
	switch {
	case len(parts) == 2 && parts[0] == "use" && mysqlName(parts[1], "demo"):
		s.selected = true
		return mysqlOK(1)
	case parts[0] == "show" && parts[1] == "tables":
		if len(parts) == 2 {
			if !selected {
				return mysqlNoDatabase()
			}
		} else if len(parts) != 4 || parts[2] != "from" || !mysqlName(parts[3], "demo") {
			return nil
		}
		var rows [][]string
		for i := range mysqlCatalog {
			rows = append(rows, []string{mysqlCatalog[i].name})
		}
		return mysqlResult("", []mysqlColumn{{"Tables_in_demo", mysqlText, mysqlNotNull}}, rows)
	case len(parts) == 2 && (parts[0] == "describe" || parts[0] == "desc"):
		tableName = parts[1]
	case (len(parts) == 4 || len(parts) == 6) && parts[0] == "show" && parts[1] == "columns" && parts[2] == "from":
		tableName = parts[3]
		if len(parts) == 6 {
			if parts[4] != "from" || !mysqlName(parts[5], "demo") || strings.Contains(tableName, ".") {
				return nil
			}
			selected = true
		}
	case len(parts) >= 4 && parts[0] == "select" && parts[2] == "from" &&
		(parts[1] == "*" || (parts[1] == "count(*)" && len(parts) == 4)):
		tableName = parts[3]
	default:
		return nil
	}
	if db, name, qualified := strings.Cut(tableName, "."); qualified {
		if !mysqlName(db, "demo") {
			return nil
		}
		selected = true
		tableName = name
	}
	for i := range mysqlCatalog {
		t := &mysqlCatalog[i]
		if !mysqlName(tableName, t.name) {
			continue
		}
		if !selected {
			return mysqlNoDatabase()
		}
		if parts[0] != "select" {
			return t.describe()
		}
		if parts[1] == "count(*)" {
			return mysqlScalar("COUNT(*)", mysqlBigInt, strconv.Itoa(len(t.rows)))
		}
		rows, ok := t.page(parts[4:])
		if !ok {
			return nil
		}
		return mysqlResult(t.name, t.columns, rows)
	}
	return nil
}

// Match only primary-key order. The fixed rows above already have that
// order. LIMIT does not allocate a caller-sized result or change the catalog.
func (t *mysqlTable) page(parts []string) ([][]string, bool) {
	if len(parts) >= 3 && parts[0] == "order" && parts[1] == "by" && mysqlName(parts[2], t.columns[0].name) {
		parts = parts[3:]
		if len(parts) > 0 && parts[0] == "asc" {
			parts = parts[1:]
		}
	}
	if len(parts) == 0 {
		return t.rows, true
	}
	if len(parts) < 2 || parts[0] != "limit" {
		return nil, false
	}
	limit, offset := parts[1], "0"
	if len(parts) == 4 && parts[2] == "offset" {
		offset = parts[3]
	} else if start, n, ok := strings.Cut(strings.Join(parts[1:], " "), ","); ok {
		offset, limit = strings.TrimSpace(start), strings.TrimSpace(n)
	} else if len(parts) != 2 {
		return nil, false
	}
	n, ok1 := mysqlPageNumber(limit)
	start, ok2 := mysqlPageNumber(offset)
	if !ok1 || !ok2 {
		return nil, false
	}
	start = min(start, len(t.rows))
	return t.rows[start:min(start+n, len(t.rows))], true
}

func mysqlPageNumber(text string) (int, bool) {
	if len(text) == 0 || len(text) > 4 {
		return 0, false
	}
	n := 0
	for _, ch := range text {
		if ch < '0' || ch > '9' {
			return 0, false
		}
		n = n*10 + int(ch-'0')
	}
	return n, n <= 1000
}
