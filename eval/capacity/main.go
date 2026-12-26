// Command capacity exercises only a new temporary Sahara database over loopback.
package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/google/uuid"
)

type latency struct {
	N   int     `json:"n"`
	P50 float64 `json:"p50_ms"`
	P95 float64 `json:"p95_ms"`
	P99 float64 `json:"p99_ms"`
}

type scaleResult struct {
	Replica            bool    `json:"replica"`
	Sessions           int     `json:"sessions"`
	Overview           latency `json:"overview_idle"`
	Metrics            latency `json:"metrics_idle"`
	Write              latency `json:"write_during_scrapes"`
	OverviewConcurrent latency `json:"overview_during_writes"`
	MetricsConcurrent  latency `json:"metrics_during_writes"`
	WritePerSecond     float64 `json:"writes_per_second"`
	MeanMutexWaitMS    float64 `json:"mean_writer_mutex_ms"`
	MeanBeginWaitMS    float64 `json:"mean_db_begin_ms"`
	PeakHeapBytes      uint64  `json:"peak_sampled_go_heap_bytes"`
	DatabaseBytes      int64   `json:"checkpointed_database_bytes"`
}

func summary(input []time.Duration) latency {
	slices.Sort(input)
	result := latency{N: len(input)}
	if result.N != 0 {
		percentile := func(p int) float64 {
			return float64(input[(result.N*p+99)/100-1]) / float64(time.Millisecond)
		}
		result.P50, result.P95, result.P99 = percentile(50), percentile(95), percentile(99)
	}
	return result
}

var protected = flag.Bool("replica", false, "include a synchronous control replica in the temporary lab")

type lab struct {
	config      config.Config
	center      *control.Server
	http        *httptest.Server
	node        string
	evidenceKey string
}

func openLab(ctx context.Context, dir string, cap int, wrap func(http.Handler) http.Handler) (*lab, error) {
	return openLabWithRate(ctx, dir, cap, 10000, wrap)
}

func openLabWithRate(ctx context.Context, dir string, cap, requestsPerMinute int, wrap func(http.Handler) http.Handler) (*lab, error) {
	cfg := config.Defaults()
	if *protected {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
		cfg.RecoveryReplica = filepath.Join(dir, "replica.db")
	}
	cfg.StateDir, cfg.MaxEvents, cfg.RequestsPerMinute = filepath.Join(dir, "center"), cap, requestsPerMinute
	cfg.AdminToken, cfg.SensorToken, cfg.PrivacyKey, cfg.AuditKey =
		strings.Repeat("a", 48), strings.Repeat("s", 48), strings.Repeat("p", 48), strings.Repeat("u", 48)
	center, err := control.New(ctx, cfg)
	if err != nil {
		return nil, err
	}
	handler := center.Handler
	if wrap != nil {
		handler = wrap(handler)
	}
	server := httptest.NewServer(handler)
	value := &lab{config: cfg, center: center, http: server}
	node, err := center.Registry.Create(ctx, nodes.CreateInput{ID: "edge-lab", Label: "Synthetic lab", ControlURL: server.URL})
	if err == nil {
		for _, line := range strings.Split(node["deployment_env"].(string), "\n") {
			name, raw, _ := strings.Cut(line, "=")
			switch name {
			case "TRAP_SENSOR_TOKEN":
				value.node = raw
			case "TRAP_EVIDENCE_KEY":
				value.evidenceKey = raw
			}
		}
		if value.node != "" && value.evidenceKey != "" {
			return value, nil
		}
		err = errors.New("node credentials missing")
	}
	value.close()
	return nil, err
}

func (value *lab) close() {
	value.http.Close()
	_ = value.center.Close()
}

func seed(ctx context.Context, value *lab, count int, anchor int64) error {
	const series = "WITH RECURSIVE fixture(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM fixture WHERE i<?1) "
	return value.center.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, series+`
 INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 SELECT printf('fixture-%06d',i),'edge-lab-http',printf('%064x',i),'0123456789abcdef01234567',
 CASE i%5 WHEN 1 THEN 'ssh' WHEN 2 THEN 'mcp' ELSE 'http' END,
 ?2-i%172800,?2-i%172800,1,CASE i%4 WHEN 0 THEN 'probing' ELSE 'observed' END,0,
 CASE i%10 WHEN 0 THEN 'suspected_agent' WHEN 1 THEN 'automation' ELSE 'unknown' END,
 CASE i%200 WHEN 0 THEN '["job_offered"]' WHEN 1 THEN '["restore_offered"]' ELSE '[]' END,'','','[]' FROM fixture`, count, anchor); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, series+`
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 SELECT printf('fixture-event-%06d',i),printf('fixture-%06d',i),1,?2-i%172800,
 CASE i%200 WHEN 0 THEN 'job_open' ELSE 'root' END,'GET',
 CASE i%200 WHEN 0 THEN '["job_offered","workflow_entry_display"]' WHEN 10 THEN '["scanner"]' ELSE '[]' END,
 'observed',0,'{"status":200}' FROM fixture`, count, anchor)
		return err
	})
}

func (value *lab) request(ctx context.Context, path string, body []byte) (int, http.Header, []byte, error) {
	method, token := http.MethodGet, value.config.AdminToken
	if body != nil {
		method, token = http.MethodPost, value.node
	}
	req, err := http.NewRequestWithContext(ctx, method, value.http.URL+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := value.http.Client().Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	return response.StatusCode, response.Header, data, err
}

func observation(index int) model.Observation {
	return model.Observation{
		EventID:  uuid.NewSHA1(uuid.NameSpaceOID, []byte("sahara-capacity/"+strconv.Itoa(index))),
		SensorID: "edge-lab-http", SessionKey: fmt.Sprintf("%064x", 200000000+index),
		PeerRef: "0123456789abcdef01234567", Transport: "http", Target: "root",
		Method: "GET", Signals: []model.Signal{},
	}
}

func (value *lab) record(ctx context.Context, index int, want int) error {
	body, err := json.Marshal(observation(index))
	if err != nil {
		return err
	}
	status, headers, data, err := value.request(ctx, "/internal/v1/interact", body)
	if err != nil {
		return err
	}
	if status != want || (want == 503 && headers.Get("Retry-After") == "") {
		return fmt.Errorf("interaction %d: status=%d want=%d body=%s", index, status, want, data)
	}
	return nil
}

func timedRead(ctx context.Context, value *lab, path string) (time.Duration, error) {
	started := time.Now()
	status, _, body, err := value.request(ctx, path, nil)
	elapsed := time.Since(started)
	if err == nil && status != http.StatusOK {
		err = fmt.Errorf("%s: status=%d body=%s", path, status, body)
	}
	return elapsed, err
}

func scale(ctx context.Context, dir string, sessions, writes, repeats int, anchor int64) (scaleResult, error) {
	result := scaleResult{Sessions: sessions}
	value, err := openLab(ctx, dir, sessions+writes+10, nil)
	if err != nil {
		return result, err
	}
	defer value.close()
	if err := seed(ctx, value, sessions, anchor); err != nil {
		return result, err
	}
	const overviewPath = "/api/v1/overview"
	const metricsPath = "/metrics"
	var over, metrics []time.Duration
	for i := 0; i <= repeats; i++ {
		o, err := timedRead(ctx, value, overviewPath)
		if err != nil {
			return result, err
		}
		m, err := timedRead(ctx, value, metricsPath)
		if err != nil {
			return result, err
		}
		if i != 0 {
			over, metrics = append(over, o), append(metrics, m)
		}
	}
	result.Overview, result.Metrics = summary(over), summary(metrics)
	writesByIndex := make([]time.Duration, writes)
	done := make(chan struct{})
	readErr := make(chan error, 1)
	var concurrentOverview, concurrentMetrics []time.Duration
	ready := make(chan struct{})
	go func() {
		defer close(readErr)
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		close(ready)
		for {
			o, err := timedRead(ctx, value, overviewPath)
			if err != nil {
				readErr <- err
				return
			}
			m, err := timedRead(ctx, value, metricsPath)
			if err != nil {
				readErr <- err
				return
			}
			concurrentOverview, concurrentMetrics = append(concurrentOverview, o), append(concurrentMetrics, m)
			select {
			case <-done:
				return
			case <-ticker.C:
			}
		}
	}()
	<-ready
	peak := make(chan uint64, 1)
	go func() {
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		var maximum uint64
		for {
			var mem runtime.MemStats
			runtime.ReadMemStats(&mem)
			maximum = max(maximum, mem.HeapAlloc)
			select {
			case <-ticker.C:
			case <-done:
				peak <- maximum
				return
			}
		}
	}()
	before := value.center.Store.WriteWait()
	started := time.Now()
	var group sync.WaitGroup
	writeErr := make(chan error, 4)
	for worker := range 4 {
		group.Go(func() {
			for i := worker; i < writes; i += 4 {
				t := time.Now()
				if err := value.record(ctx, i, http.StatusOK); err != nil {
					writeErr <- err
					return
				}
				writesByIndex[i] = time.Since(t)
			}
		})
	}
	group.Wait()
	elapsed := time.Since(started)
	after := value.center.Store.WriteWait()
	close(done)
	close(writeErr)
	if err := errors.Join(<-readErr, <-writeErr); err != nil {
		return result, err
	}
	result.PeakHeapBytes = <-peak
	result.Write = summary(writesByIndex)
	result.OverviewConcurrent, result.MetricsConcurrent = summary(concurrentOverview), summary(concurrentMetrics)
	result.Replica = *protected
	result.WritePerSecond = float64(writes) / elapsed.Seconds()
	if n := float64(after.Starts - before.Starts); n > 0 {
		result.MeanMutexWaitMS = float64(after.MutexNanos-before.MutexNanos) / n / 1e6
		result.MeanBeginWaitMS = float64(after.BeginNanos-before.BeginNanos) / n / 1e6
	}
	if _, err := value.center.Store.DB.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		return result, err
	}
	info, err := os.Stat(value.center.Store.Path)
	if err == nil {
		result.DatabaseBytes = info.Size()
	}
	return result, err
}

func main() {
	sizes := flag.String("sizes", "1000,10000,50000,100000", "comma separated seed session counts")
	writes := flag.Int("writes", 1200, "number of concurrent writes per scale")
	repeats := flag.Int("reads", 25, "single read samples per endpoint per scale")
	anchor := flag.Int64("anchor", time.Now().Unix(), "identical fixture reference time for comparable runs")
	recoverCount := flag.Int("recovery", 0, "use only the outage test with this many queued records (minimum 10)")
	outage := flag.Duration("outage", 0, "pace recovery inputs over this wall-clock outage; requires -recovery")
	pressureCount := flag.Int("pressure", 0, "use only the loopback pressure test with this many rejected inputs (10000 to 100000)")
	production := productionFlags()
	flag.Parse()
	if (production.LoadOnly || production.MeasureBurst) && production.Binary == "" {
		fmt.Fprintln(os.Stderr, "production load and burst modes require -production-binary")
		os.Exit(2)
	}
	if production.Binary != "" {
		report, err := runProduction(*production)
		if outputErr := jsonResult(report); outputErr != nil {
			fmt.Fprintln(os.Stderr, outputErr)
			os.Exit(1)
		}
		if err != nil {
			os.Exit(1)
		}
		return
	}
	if err := run(*sizes, *writes, *repeats, *anchor, *recoverCount, *outage, *pressureCount); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(sizes string, writes, reads int, anchor int64, recoverCount int, outage time.Duration, pressureCount int) error {
	if writes < 4 || reads < 1 || recoverCount < 0 || (recoverCount > 0 && recoverCount < 10) ||
		outage < 0 || outage > 24*time.Hour || (outage > 0 && recoverCount == 0) {
		return errors.New("invalid sample count or outage duration")
	}
	if pressureCount < 0 || (pressureCount > 0 && (pressureCount < 10000 || pressureCount > 100000 || recoverCount > 0)) {
		return errors.New("pressure requires 10000 to 100000 rejected inputs, independently of recovery")
	}
	ctx, cancel := context.WithTimeout(context.Background(), outage+15*time.Minute)
	defer cancel()
	root, err := os.MkdirTemp("", "sahara-capacity-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	encoder := json.NewEncoder(os.Stdout)
	if pressureCount > 0 {
		result, err := pressure(ctx, root, pressureCount)
		if err != nil {
			return err
		}
		return encoder.Encode(result)
	}
	if recoverCount > 0 {
		result, err := recovery(ctx, root, recoverCount, outage)
		if err != nil {
			return err
		}
		return encoder.Encode(result)
	}
	for _, raw := range strings.Split(sizes, ",") {
		count, err := strconv.Atoi(raw)
		if err != nil || count < 1 {
			return fmt.Errorf("invalid scale %q", raw)
		}
		result, err := scale(ctx, filepath.Join(root, raw), count, writes, reads, anchor)
		if err != nil {
			return fmt.Errorf("%d sessions: %w", count, err)
		}
		if err := encoder.Encode(result); err != nil {
			return err
		}
	}
	return nil
}
