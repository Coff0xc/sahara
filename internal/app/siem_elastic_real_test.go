package app

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/siem"
	"github.com/Coff0xc/sahara/internal/siemexport"
	"github.com/google/uuid"
)

// Executed only by the dedicated disposable Elasticsearch contract. The
// independent verifier uses the privileged fixture identity solely against
// its own loopback service; normal Sahara delivery uses an index-only key.
func TestElasticActualReceiverContract(t *testing.T) {
	if os.Getenv("SAHARA_ELASTIC_CONTRACT") != "1" {
		t.Skip("requires the dedicated real loopback Elasticsearch contract")
	}
	ctx := t.Context()
	origin := os.Getenv("SAHARA_ELASTIC_ORIGIN")
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() != "127.0.0.1" || parsed.Port() == "" || parsed.Path != "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		t.Fatal("require dedicated HTTPS loopback fixture")
	}
	caPath, passwordPath := os.Getenv("SAHARA_ELASTIC_CA_FILE"), os.Getenv("SAHARA_ELASTIC_PASSWORD_FILE")
	ca, err := os.ReadFile(caPath)
	if err != nil {
		t.Fatal("fixture CA unavailable")
	}
	password, err := os.ReadFile(passwordPath)
	if err != nil {
		t.Fatal("fixture authentication unavailable")
	}
	defer clear(password)
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		t.Fatal("invalid fixture CA")
	}
	admin := &http.Client{Transport: &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}}, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer admin.CloseIdleConnections()
	request := func(method, path string, input any, expected int, destination any, apiKey string) {
		t.Helper()
		var body []byte
		if input != nil {
			var err error
			body, err = json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
		}
		r, err := http.NewRequestWithContext(ctx, method, origin+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if apiKey == "" {
			r.SetBasicAuth("elastic", strings.TrimSpace(string(password)))
		} else {
			r.Header.Set("Authorization", "ApiKey "+apiKey)
		}
		if input != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		response, err := admin.Do(r)
		if err != nil {
			t.Fatal("isolated receiver request failed", method, path)
		}
		defer response.Body.Close()
		if response.StatusCode != expected {
			t.Fatalf("isolated receiver %s %s status %d, want %d", method, path, response.StatusCode, expected)
		}
		if destination != nil && json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(destination) != nil {
			t.Fatal("invalid independent receiver response", path)
		}
	}
	var version struct {
		Version struct {
			Number string `json:"number"`
		} `json:"version"`
	}
	request("GET", "/", nil, 200, &version, "")
	if version.Version.Number != "8.19.27" {
		t.Fatal("unexpected Elasticsearch fixture version", version.Version.Number)
	}
	root, site := testLocalSite(t)
	cfg, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	hub, err := control.New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	source := httptest.NewServer(hub.Handler)
	defer source.Close()
	node, err := site.roleConfig(root, "sensor")
	if err != nil {
		t.Fatal(err)
	}
	private := siteSnapshotFolder(t)
	sourceToken := filepath.Join(private, "source.token")
	if err := Run(ctx, []string{"service-account", "issue", "--site", root, "--id", "elastic-test", "--role", "siem", "--output", sourceToken}, io.Discard, io.Discard); err != nil {
		t.Fatal("fixture SIEM account", err)
	}
	var ids []string
	for _, target := range []model.Target{"root", "status", "robots"} {
		id := uuid.New()
		observation := model.Observation{EventID: id, SensorID: node.SensorID, SessionKey: strings.Repeat("c", 64), PeerRef: strings.Repeat("f", 24), Transport: "http", Target: target, Method: "GET", Respond: true}
		raw, err := json.Marshal(observation)
		if err != nil {
			t.Fatal(err)
		}
		r, err := http.NewRequestWithContext(ctx, "POST", source.URL+"/internal/v1/interact", bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", "Bearer "+node.SensorToken)
		r.Header.Set("Content-Type", "application/json")
		response, err := source.Client().Do(r)
		if err != nil {
			t.Fatal("normal local admission")
		}
		_ = response.Body.Close()
		if response.StatusCode != 200 {
			t.Fatal("normal local admission", response.StatusCode)
		}
		ids = append(ids, id.String())
	}
	export := filepath.Join(siteSnapshotFolder(t), "export")
	var output bytes.Buffer
	if err := Run(ctx, []string{"siem", "pull", "--url", source.URL, "--directory", export, "--token-file", sourceToken, "--format", "elastic", "--rate", "120", "--retries", "0"}, &output, io.Discard); err != nil {
		t.Fatal("normal SIEM pull", err)
	}
	var report siemexport.Report
	if json.Unmarshal(output.Bytes(), &report) != nil || report.Events != 3 {
		t.Fatal("source export denominator", report)
	}
	files, err := filepath.Glob(filepath.Join(export, "part-*.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]any{}
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		lines := bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n"))
		if len(lines)%2 != 0 {
			t.Fatal("unexpected published bulk format")
		}
		for i := 1; i < len(lines); i += 2 {
			var event siem.Event
			var document any
			if json.Unmarshal(lines[i], &event) != nil || json.Unmarshal(lines[i], &document) != nil || expected[event.Event.ID] != nil {
				t.Fatal("invalid or duplicate published document")
			}
			expected[event.Event.ID] = document
		}
	}
	if len(expected) != len(ids) {
		t.Fatal("published count", len(expected))
	}
	for _, id := range ids {
		if expected[id] == nil {
			t.Fatal("published event identity mismatch")
		}
	}
	// Only the first known benign synthetic document is rejected by this
	// authorized local test pipeline; later documents exercise real partial
	// bulk acceptance before the rejected item is independently reviewed.
	request("PUT", "/_ingest/pipeline/sahara-lab-reject", map[string]any{"processors": []any{map[string]any{"fail": map[string]string{"if": "ctx.event != null && ctx.event.id == '" + ids[0] + "'", "message": "approved local test rejection"}}}}, 200, nil, "")
	request("PUT", "/sahara-events", map[string]any{"settings": map[string]any{"index.default_pipeline": "sahara-lab-reject", "number_of_shards": 1, "number_of_replicas": 0}}, 200, nil, "")
	var key struct {
		Encoded string `json:"encoded"`
	}
	request("POST", "/_security/api_key", map[string]any{"name": "sahara-contract-index-only", "role_descriptors": map[string]any{"writer": map[string]any{"cluster": []string{}, "indices": []any{map[string]any{"names": []string{"sahara-events"}, "privileges": []string{"index"}}}}}}, 200, &key, "")
	if key.Encoded == "" {
		t.Fatal("missing isolated index API key")
	}
	credential := filepath.Join(private, "receiver.token")
	if privatefile.WriteExclusive(credential, []byte(key.Encoded+"\n")) != nil {
		t.Fatal("private fixture key")
	}
	request("GET", "/sahara-events/_search", nil, 403, nil, key.Encoded)
	deliver := func(wantSuccess bool, extra ...string) siemexport.DeliveryReport {
		t.Helper()
		var out bytes.Buffer
		args := append([]string{"siem", "deliver", "--directory", export}, extra...)
		err := Run(ctx, args, &out, io.Discard)
		var result siemexport.DeliveryReport
		if (err == nil) != wantSuccess || json.Unmarshal(out.Bytes(), &result) != nil {
			t.Fatal("receiver delivery state", result, err)
		}
		return result
	}
	connection := []string{"--url", origin, "--credential-file", credential, "--ca-file", caPath, "--max-requests", "1", "--rate", "120"}
	partial := deliver(false, connection...)
	if partial.Confirmed != 2 || partial.Failed != 1 || len(partial.Issues) != 1 || partial.Issues[0].Position != 1 {
		t.Fatal("real partial receiver outcome", partial)
	}
	checkIndex := func(want int, missing string) {
		t.Helper()
		request("POST", "/sahara-events/_refresh", nil, 200, nil, "")
		var result struct {
			Hits struct {
				Total struct {
					Value int `json:"value"`
				} `json:"total"`
				Hits []struct {
					ID       string `json:"_id"`
					Document any    `json:"_source"`
				} `json:"hits"`
			} `json:"hits"`
		}
		request("GET", "/sahara-events/_search?size=10", nil, 200, &result, "")
		if result.Hits.Total.Value != want || len(result.Hits.Hits) != want {
			t.Fatal("independent searchable count mismatch", result.Hits.Total.Value, want)
		}
		seen := map[string]bool{}
		for _, item := range result.Hits.Hits {
			if item.ID == missing || seen[item.ID] || !reflect.DeepEqual(expected[item.ID], item.Document) {
				t.Fatal("actual index document content mismatch")
			}
			seen[item.ID] = true
		}
	}
	checkIndex(2, ids[0])
	request("PUT", "/sahara-events/_settings", map[string]any{"index.default_pipeline": "_none"}, 200, nil, "")
	approved := deliver(true, "--review-id", partial.Issues[0].ReviewID, "--decision", "retry")
	if approved.Ready != 1 || approved.Requests != 0 {
		t.Fatal("independent retry decision", approved)
	}
	final := deliver(true, connection...)
	if final.Confirmed != 3 || final.State != "settled" || final.Requests != 1 {
		t.Fatal("actual retried receiver delivery", final)
	}
	checkIndex(3, "")
	if repeated := deliver(true, connection...); repeated.Requests != 0 || repeated.Confirmed != 3 {
		t.Fatal("settled export resent data", repeated)
	}
	checkIndex(3, "")
	t.Logf("actual Elasticsearch %s: normal source events=3 real partial confirmations=2 missing=1, independent index verified before/after authorized retry, exact documents=3, settled requests=0", version.Version.Number)
}
