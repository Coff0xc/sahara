// Standalone optional client interoperability check. No driver dependencies
// are added to the Sahara module, build, or deployed sensor.
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/netip"
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
	"github.com/redis/go-redis/v9"
)

func main() {
	if len(os.Args) != 3 {
		log.Fatal("missing fixture addresses")
	}
	for _, addr := range os.Args[1:] {
		ap, err := netip.ParseAddrPort(addr)
		if err != nil || !ap.Addr().IsLoopback() {
			log.Fatal("loopback required")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, protocol := range []int{2, 3} {
		if err := checkRedis(ctx, os.Args[1], protocol); err != nil {
			log.Fatalf("Redis protocol %d: %v", protocol, err)
		}
	}
	if err := checkMySQL(ctx, os.Args[2]); err != nil {
		log.Fatal(err)
	}
	build, ok := debug.ReadBuildInfo()
	if !ok {
		log.Fatal("missing client build metadata")
	}
	versions := map[string]string{}
	for _, dep := range build.Deps {
		if dep.Replace == nil {
			versions[dep.Path] = dep.Version
		}
	}
	fmt.Printf("go-redis/v9 %s go-sql-driver/mysql %s\n", versions["github.com/redis/go-redis/v9"], versions["github.com/go-sql-driver/mysql"])
}

func checkRedis(ctx context.Context, addr string, protocol int) error {
	client := redis.NewClient(&redis.Options{Addr: addr, Protocol: protocol, MaxRetries: -1})
	defer client.Close()
	if pong, err := client.Ping(ctx).Result(); err != nil || pong != "PONG" {
		return errors.New("unexpected PING result")
	}
	if status, err := client.Get(ctx, "demo:status").Result(); err != nil || status != "ready" {
		return errors.New("unexpected synthetic status")
	}
	if err := client.Get(ctx, "demo:none").Err(); !errors.Is(err, redis.Nil) {
		return errors.New("unexpected missing key result")
	}
	p := client.Pipeline()
	size := p.DBSize(ctx)
	values := p.MGet(ctx, "demo:version", "demo:none", "demo:queue", "demo:status")
	count := p.Exists(ctx, "demo:queue", "demo:none", "demo:queue")
	summary := p.HGetAll(ctx, "demo:summary")
	fields := p.HMGet(ctx, "demo:summary", "jobs", "missing", "jobs")
	queue := p.LRange(ctx, "demo:queue", -2, -1)
	stations := p.SMembers(ctx, "demo:stations")
	priority := p.ZRangeWithScores(ctx, "demo:priority", 0, -1)
	score := p.ZScore(ctx, "demo:priority", "job-021")
	if _, err := p.Exec(ctx); err != nil {
		return errors.New("read-only catalog pipeline failed")
	}
	if size.Val() != 6 || count.Val() != 2 || !slices.Equal(values.Val(), []any{"2.0.0", nil, nil, "ready"}) ||
		!slices.Equal(fields.Val(), []any{"3", nil, "3"}) || summary.Val()["station"] != "press-01" ||
		!slices.Equal(queue.Val(), []string{"job-023", "job-024"}) || len(stations.Val()) != 3 ||
		!slices.Contains(stations.Val(), "press-01") || len(priority.Val()) != 3 ||
		priority.Val()[0].Member != "job-023" || priority.Val()[1].Score != 2.5 || score.Val() != 2.5 {
		return errors.New("synthetic queue results disagree")
	}
	if err := client.Get(ctx, "demo:queue").Err(); err == nil || !strings.HasPrefix(err.Error(), "WRONGTYPE ") {
		return errors.New("type mismatch not reported")
	}
	// Exercise only the three exact, bounded pages of this loopback fixture.
	want := [][]string{{"demo:priority", "demo:queue"}, {"demo:stations", "demo:status"}, {"demo:summary", "demo:version"}}
	for i, names := range want {
		keys, next, err := client.Scan(ctx, uint64(2*i), "demo:*", 2).Result()
		if err != nil || next != uint64(2*(i+1)%6) || !slices.Equal(keys, names) {
			return errors.New("unexpected synthetic page")
		}
	}
	keys, next, err := client.ScanType(ctx, 0, "demo:*", 6, "hash").Result()
	if err != nil || next != 0 || !slices.Equal(keys, []string{"demo:summary"}) {
		return errors.New("unexpected synthetic hash page")
	}
	return nil
}

func checkMySQL(ctx context.Context, addr string) error {
	db, err := sql.Open("mysql", "demo@tcp("+addr+")/?timeout=2s&readTimeout=3s")
	if err != nil {
		return err
	}
	defer db.Close()
	if err = db.PingContext(ctx); err != nil {
		return err
	}
	for _, q := range []struct {
		sql  string
		want sql.NullString
	}{
		{"SELECT 1", sql.NullString{String: "1", Valid: true}},
		{"SELECT VERSION()", sql.NullString{String: "8.0.36-demo", Valid: true}},
		{"SELECT DATABASE()", sql.NullString{}},
		{"SHOW DATABASES", sql.NullString{String: "demo", Valid: true}},
	} {
		var got sql.NullString
		if err = db.QueryRowContext(ctx, q.sql).Scan(&got); err != nil {
			return err
		}
		if got != q.want {
			return fmt.Errorf("%s returned %v", q.sql, got)
		}
	}
	if err = db.QueryRowContext(ctx, "SELECT 2").Scan(new(int)); err == nil {
		return errors.New("unsupported query accepted")
	}
	return checkMySQLCatalog(ctx, db, addr)
}
