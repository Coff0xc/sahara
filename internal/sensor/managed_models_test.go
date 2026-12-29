package sensor

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/localproto"
	"github.com/Coff0xc/sahara/internal/model"
)

func TestLocalResourceContracts(t *testing.T) {
	v := &Runtime{}
	v.SetListening(true)
	s := httptest.NewServer(v.Handler())
	defer s.Close()
	get := func(route string, dst any) string {
		t.Helper()
		resp, err := s.Client().Get(s.URL + route)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, 8192))
		if err != nil || resp.StatusCode != 200 || resp.Header.Get("ETag") != fmt.Sprintf(`"%x"`, sha256.Sum256(b)) {
			t.Fatal("missing resource or wrong digest", route, err)
		}
		if dst != nil {
			if err := json.Unmarshal(b, dst); err != nil {
				t.Fatal(err)
			}
		}
		return string(b)
	}
	var index struct {
		Models []struct{ ID, Catalog string }
	}
	get(normalModelsPath, &index)
	routes := map[string]string{}
	for _, m := range index.Models {
		routes[m.ID] = m.Catalog
	}
	var cloud struct {
		Namespace string
		Services  []struct {
			ID             string
			Desired, Ready int
		}
	}
	var k8s struct {
		Kind  string
		Items []struct {
			Metadata struct{ Name, Namespace string }
			Spec     struct{ Replicas int }
			Status   struct{ ReadyReplicas int }
		}
	}
	var containers []struct {
		State  string
		Labels struct{ Namespace, Service string }
	}
	get(routes["cloud"], &cloud)
	get(routes["kubernetes"], &k8s)
	get(routes["docker"], &containers)
	if cloud.Namespace != "training" || len(cloud.Services) != 2 || len(k8s.Items) != 2 || k8s.Kind != "DeploymentList" || len(containers) != 2 {
		t.Fatal("unexpected synthetic inventory")
	}
	for i, service := range cloud.Services {
		deployment := k8s.Items[i]
		if deployment.Metadata.Name != service.ID || deployment.Metadata.Namespace != cloud.Namespace || deployment.Spec.Replicas != service.Desired || deployment.Status.ReadyReplicas != service.Ready {
			t.Fatal("deployment drift")
		}
		running := 0
		for _, c := range containers {
			if c.State == "running" && c.Labels.Namespace == cloud.Namespace && c.Labels.Service == service.ID {
				running++
			}
		}
		if running != service.Ready {
			t.Fatal("container drift")
		}
	}
	var shares struct {
		Shares []struct{ Access, Files string }
	}
	var files struct{ Files []struct{ Content string } }
	var desktops struct {
		Desktops []struct{ Access, Details string }
	}
	var details struct {
		Guide        string
		Applications []string
	}
	get(routes["shares"], &shares)
	get(routes["desktops"], &desktops)
	if len(shares.Shares) != 1 || shares.Shares[0].Access != "read_only" || shares.Shares[0].Files != routes["files"] ||
		len(desktops.Desktops) != 1 || desktops.Desktops[0].Access != "view_only" {
		t.Fatal("invalid read-only references")
	}
	get(shares.Shares[0].Files, &files)
	get(desktops.Desktops[0].Details, &details)
	if len(files.Files) != 1 || details.Guide != files.Files[0].Content || get(details.Guide, nil) != fileGuide || len(details.Applications) != 1 || details.Applications[0] != cloud.Services[0].ID {
		t.Fatal("resource link mismatch")
	}
	for _, m := range v.localModels()[model.LocalFiles:] {
		if !m.Enabled || m.Served == 0 || m.Rejected != 0 {
			t.Fatal("missing model reads", m)
		}
	}
}

func TestManagedLoopbackLifecycle(t *testing.T) {
	v := &Runtime{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dns, err := localproto.OpenDNS(0)
	if err != nil {
		t.Fatal(err)
	}
	v.Config.LocalDNSPort = dns.LocalAddr().(*net.UDPAddr).Port
	addr := dns.LocalAddr().String()
	dns.Close()
	pg, err := localproto.OpenPostgres(0)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	v.Config.LocalPostgresPort = pg.Addr().(*net.TCPAddr).Port
	// A failed second bind must close the first socket.
	if closeAll, err := v.StartLocalModels(ctx, cancel); err == nil {
		closeAll()
		t.Fatal("bound an occupied port")
	}
	pg.Close()
	closeAll, err := v.StartLocalModels(ctx, cancel)
	if err != nil {
		t.Fatal(err)
	}
	defer closeAll()
	resolver := net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}
	short, stop := context.WithTimeout(ctx, 4*time.Second)
	defer stop()
	ips, err := resolver.LookupIP(short, "ip4", localproto.DNSName)
	if err != nil || len(ips) != 1 || ips[0].String() != "192.0.2.10" {
		t.Fatal(ips, err)
	}
	if os.Getenv("SAHARA_TEST_LOCAL_POSTGRES") == "1" {
		check, done := context.WithTimeout(ctx, 90*time.Second)
		defer done()
		cmd := exec.CommandContext(check, "go", "run", "-mod=readonly", ".", strconv.Itoa(v.Config.LocalPostgresPort))
		cmd.Dir = "../localproto/testdata/clientcheck"
		cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local")
		if body, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(err, string(body))
		}
		if row := v.localModels()[model.LocalPostgres]; row.Served != 2 || row.Rejected != 1 {
			t.Fatal("missing query count", row)
		}
	}
	// The UDP client can receive the reply before the server's successful
	// WriteTo returns and the observation callback increments the counter.
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	rows := v.localModels()
	for rows[model.LocalDNS].Served < 1 {
		select {
		case <-ticker.C:
			rows = v.localModels()
		case <-short.Done():
			t.Fatal("DNS reply was not counted", rows)
		}
	}
	if !rows[model.LocalDNS].Enabled || !rows[model.LocalPostgres].Enabled {
		t.Fatal(rows)
	}
	closeAll()
	if v.localModels()[model.LocalDNS].Enabled || v.localModels()[model.LocalPostgres].Enabled {
		t.Fatal("stopped models still enabled")
	}
}
