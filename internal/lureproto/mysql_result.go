package lureproto

import "encoding/binary"

// This fixture uses only the short (one-byte length) text protocol subset.
// NUL is reserved internally for SQL NULL. A real empty string has length 0.
const (
	mysqlNull      = "\x00"
	mysqlMaxResult = 2048
	mysqlText      = 0xfd
	mysqlDecimal   = 0xf6
	mysqlInt       = 0x03
	mysqlBigInt    = 0x08
	mysqlNotNull   = 0x01
	mysqlPrimary   = 0x02
)

type mysqlTable struct {
	name    string
	columns []mysqlColumn
	rows    [][]string
}

type mysqlColumn struct {
	name  string
	kind  byte
	flags uint16
}

// One source for DESCRIBE and Protocol::ColumnDefinition41. Numeric fields
// use the binary character set. Text is at most 64 ASCII characters, with
// the declared length in bytes for the handshake's utf8mb3 character set.
func (f mysqlColumn) metadata() (typ string, charset uint16, width uint32, scale byte) {
	switch f.kind {
	case mysqlInt:
		return "int", 63, 11, 0
	case mysqlBigInt:
		return "bigint", 63, 20, 0
	case mysqlDecimal:
		return "decimal(4,1)", 63, 6, 1
	case mysqlText:
		return "varchar(64)", 33, 192, 0
	default:
		return "", 0, 0, 0
	}
}

func (t *mysqlTable) describe() []byte {
	cols := []mysqlColumn{
		{"Field", mysqlText, mysqlNotNull}, {"Type", mysqlText, mysqlNotNull},
		{"Null", mysqlText, mysqlNotNull}, {"Key", mysqlText, mysqlNotNull},
		{"Default", mysqlText, 0}, {"Extra", mysqlText, mysqlNotNull},
	}
	var rows [][]string
	for _, f := range t.columns {
		nullable, key := "YES", ""
		if f.flags&mysqlNotNull != 0 {
			nullable = "NO"
		}
		if f.flags&mysqlPrimary != 0 {
			key = "PRI"
		}
		typ, _, _, _ := f.metadata()
		rows = append(rows, []string{f.name, typ, nullable, key, mysqlNull, ""})
	}
	return mysqlResult("", cols, rows)
}

func mysqlScalar(name string, kind byte, value string) []byte {
	flags := uint16(mysqlNotNull)
	if value == mysqlNull {
		flags = 0
	}
	return mysqlResult("", []mysqlColumn{{name, kind, flags}}, [][]string{{value}})
}

func mysqlResult(table string, columns []mysqlColumn, rows [][]string) []byte {
	if len(columns) == 0 || len(columns) > 6 || len(rows) > 6 || len(table) > 64 {
		return nil
	}
	schema := ""
	if table != "" {
		schema = "demo"
	}
	out := make([]byte, 0, 1024)
	seq := byte(1)
	packet := func(p []byte) bool {
		if len(out)+4+len(p) > mysqlMaxResult {
			return false
		}
		out = append(out, byte(len(p)), byte(len(p)>>8), 0, seq)
		out = append(out, p...)
		seq++
		return true
	}
	packet([]byte{byte(len(columns))})
	for _, f := range columns {
		typ, charset, width, scale := f.metadata()
		if typ == "" || f.name == "" || len(f.name) > 64 {
			return nil
		}
		origin := ""
		if table != "" {
			origin = f.name
		}
		var p []byte
		for _, v := range []string{"def", schema, table, table, f.name, origin} {
			p = append(p, byte(len(v)))
			p = append(p, v...)
		}
		p = append(p, 0x0c)
		p = binary.LittleEndian.AppendUint16(p, charset)
		p = binary.LittleEndian.AppendUint32(p, width)
		p = append(p, f.kind)
		p = binary.LittleEndian.AppendUint16(p, f.flags)
		p = append(p, scale, 0, 0)
		if !packet(p) {
			return nil
		}
	}
	// CLIENT_DEPRECATE_EOF is deliberately not offered.
	eof := []byte{0xfe, 0, 0, 2, 0}
	if !packet(eof) {
		return nil
	}
	for _, row := range rows {
		if len(row) != len(columns) {
			return nil
		}
		var p []byte
		for i, v := range row {
			if len(v) > 64 {
				return nil
			}
			if v == mysqlNull {
				if columns[i].flags&mysqlNotNull != 0 {
					return nil
				}
				p = append(p, 0xfb)
			} else {
				p = append(p, byte(len(v)))
				p = append(p, v...)
			}
		}
		if !packet(p) {
			return nil
		}
	}
	if !packet(eof) {
		return nil
	}
	return out
}
