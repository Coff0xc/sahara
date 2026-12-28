package main

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/go-sql-driver/mysql"
)

// Only check the two fixed, local demo tables. Acquire one physical
// connection to ensure schema selection and refusal recovery are real.
func checkMySQLCatalog(ctx context.Context, db *sql.DB, addr string) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return errors.New("demo connection unavailable")
	}
	defer conn.Close()
	if conn.PingContext(ctx) != nil {
		return errors.New("demo ping failed")
	}
	var code *mysql.MySQLError
	var name string
	if err := conn.QueryRowContext(ctx, "SHOW TABLES").Scan(&name); !errors.As(err, &code) || code.Number != 1046 {
		return errors.New("missing database not reported")
	}
	tables, err := conn.QueryContext(ctx, "SHOW TABLES FROM demo")
	if err != nil {
		return errors.New("demo catalog unavailable")
	}
	defer tables.Close()
	for _, expected := range []string{"jobs", "stations"} {
		if !tables.Next() || tables.Scan(&name) != nil || name != expected {
			return errors.New("unexpected demo table")
		}
	}
	if tables.Next() || tables.Err() != nil || tables.Close() != nil {
		return errors.New("catalog terminator missing")
	}
	if _, err := conn.ExecContext(ctx, "USE demo"); err != nil ||
		conn.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&name) != nil || name != "demo" {
		return errors.New("schema selection failed")
	}
	var field, typ, nullable, key, extra string
	var defaultValue sql.NullString
	if conn.QueryRowContext(ctx, "DESCRIBE jobs").Scan(&field, &typ, &nullable, &key, &defaultValue, &extra) != nil ||
		field != "job_id" || typ != "varchar(64)" || nullable != "NO" || key != "PRI" || defaultValue.Valid || extra != "" {
		return errors.New("unexpected catalog metadata")
	}
	// QueryRow closes a multi-row result after its first row. The client
	// must still be able to read the next result on this connection.
	var count int
	if conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM jobs").Scan(&count) != nil || count != 3 {
		return errors.New("demo job count differs")
	}
	type job struct {
		id, station, priority, status string
		note                          sql.NullString
	}
	want := []job{
		{"job-021", "press-01", "2.5", "ready", sql.NullString{}},
		{"job-023", "press-02", "1.0", "ready", sql.NullString{Valid: true}},
		{"job-024", "press-03", "4.0", "queued", sql.NullString{String: "shift-b", Valid: true}},
	}
	for i, query := range []string{
		"SELECT * FROM jobs ORDER BY job_id LIMIT 2",
		"SELECT * FROM demo.jobs ORDER BY job_id ASC LIMIT 2 OFFSET 2",
		"SELECT * FROM jobs LIMIT 4,2",
	} {
		rows, err := conn.QueryContext(ctx, query)
		if err != nil {
			return errors.New("demo page unavailable")
		}
		defer rows.Close()
		fields, err := rows.ColumnTypes()
		if err != nil || len(fields) != 5 {
			return errors.New("missing demo page metadata")
		}
		for k, want := range []string{"job_id", "station", "priority", "status", "note"} {
			nullable, ok := fields[k].Nullable()
			if !ok || nullable != (k == 4) || fields[k].Name() != want {
				return errors.New("unexpected demo column name or nullability")
			}
		}
		precision, scale, ok := fields[2].DecimalSize()
		if !ok || fields[2].DatabaseTypeName() != "DECIMAL" || precision != 4 || scale != 1 {
			return errors.New("incorrect demo priority metadata")
		}
		var got []job
		for rows.Next() {
			var j job
			if len(got) >= 2 || rows.Scan(&j.id, &j.station, &j.priority, &j.status, &j.note) != nil {
				return errors.New("malformed demo row")
			}
			got = append(got, j)
		}
		if rows.Err() != nil || rows.Close() != nil || !slices.Equal(got, want[min(i*2, 3):min(i*2+2, 3)]) {
			return errors.New("incorrect demo page")
		}
	}
	if err := conn.QueryRowContext(ctx, "SELECT * FROM jobs LIMIT 1001").Scan(&name); !errors.As(err, &code) || code.Number != 1290 {
		return errors.New("oversize demo page accepted")
	}
	var capacity int
	var status string
	if conn.QueryRowContext(ctx, "SELECT * FROM stations ORDER BY station LIMIT 1").Scan(&name, &capacity, &status) != nil ||
		name != "press-01" || capacity != 3 || status != "ready" || conn.PingContext(ctx) != nil {
		return errors.New("could not reuse demo connection")
	}
	// The driver only includes the schema after capability negotiation.
	selected, err := sql.Open("mysql", "demo@tcp("+addr+")/demo?timeout=2s&readTimeout=3s")
	if err != nil {
		return errors.New("demo connection setup failed")
	}
	defer selected.Close()
	if selected.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&name) != nil || name != "demo" {
		return errors.New("initial demo schema unavailable")
	}
	return nil
}
