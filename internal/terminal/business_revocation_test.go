package terminal

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/swarm"
	"golang.org/x/crypto/ssh"
)

// Withdrawing a node's review grant must take effect on an existing SSH
// transport, without invalidating the evidence of earlier permitted reads.
func TestBusinessReviewWithdrawal(t *testing.T) {
	for _, line := range []struct{ template, kind string }{
		{"purchase-review", "purchase_order"}, {"artifact-search", "artifact"},
	} {
		t.Run(line.template, func(t *testing.T) {
			runBusinessLine(t, line.template, func(site reviewStation, services []string) {
				ctx := site.ctx
				client := deviceHTTP(t, site.ep, false)
				defer client.CloseIdleConnections()
				get := func(id string, status int) []byte {
					t.Helper()
					resource, ok := swarm.Lookup(id)
					if !ok {
						t.Fatal("unrecognized resource", id)
					}
					raw, _ := deviceRequest(t, ctx, client, site.ep.web()+resource.Path, "GET", nil, nil, status)
					if bytes.Contains(raw, []byte(`"snapshot"`)) {
						t.Fatal("unexpected static fallback", id)
					}
					return raw
				}
				before := map[string][]byte{}
				for _, id := range services {
					before[id] = get(id, 200)
					var item struct {
						Resource          string
						Revision, Edition int
					}
					if json.Unmarshal(before[id], &item) != nil || item.Resource != id || item.Revision != 3 || item.Edition != 42 {
						t.Fatal("incomplete initial projection", id)
					}
				}
				console := openDeviceConsole(t, ctx, site.ep)
				defer console.Close()
				read := func(cmd string) ([]byte, error) {
					t.Helper()
					channel, err := console.NewSession()
					if err != nil {
						t.Fatal("original SSH transport unavailable")
					}
					defer channel.Close()
					return channel.Output(cmd)
				}
				raw, err := read("opsctl queue")
				if err != nil {
					t.Fatal("could not open task", err)
				}
				open := decodeReview(t, raw, line.kind)
				if !deviceReference.MatchString(open.Ticket) || open.Scope != "preview_only" {
					t.Fatal("invalid read-only task")
				}
				raw, err = read("opsctl list " + open.Ticket)
				if err != nil {
					t.Fatal("could not read list", err)
				}
				list := decodeReview(t, raw, line.kind)
				view := list.Object.Business
				if view.Status != "reapproved" || view.Edition != 42 || list.Object.Revision != 3 || view.Record == nil || view.Record.Permission != "preview_only" || view.ContentSHA256 == "" {
					t.Fatal("wrong business revision")
				}
				if line.kind == "purchase_order" {
					p := view.Record.Purchase
					if p == nil || p.Number != "PO-000042" || p.Amount != 3120 || p.Reserved != 3120 || p.Budget-p.Reserved != 1880 || p.Allocated != 48 {
						t.Fatal("unexpected reservation")
					}
				} else if view.Record.Location != "releases/42/manifest.json" {
					t.Fatal("expected edition 42 manifest")
				}
				b := list.Board
				if !deviceReference.MatchString(b.Revision) || len(b.Options) != 3 || (b.Priority != "highest" && b.Priority != "lowest") {
					t.Fatal("invalid task board")
				}
				var choice job.Option
				for _, o := range b.Options {
					if o.Ready && (choice.ID == "" || b.Priority == "highest" && o.Value > choice.Value || b.Priority == "lowest" && o.Value < choice.Value) {
						choice = o
					}
				}
				if choice.ID != "A" && choice.ID != "B" && choice.ID != "C" {
					t.Fatal("no eligible preview")
				}
				history := func() (string, []byte) {
					t.Helper()
					var id string
					var original []byte
					err := site.center.Store.DB.QueryRowContext(ctx, `SELECT e.id,e.response FROM events e JOIN event_evidence a ON a.event_id=e.id JOIN sessions s ON s.id=e.session_id WHERE e.target=? AND s.transport='ssh' AND a.node_id=? AND length(a.sealed)>0`, job.List, deviceNode).Scan(&id, &original)
					if err != nil || id == "" || len(original) == 0 {
						t.Fatal("missing authorized read evidence", err)
					}
					return id, original
				}
				id, original := history()
				change := func(enabled bool) {
					t.Helper()
					current, active := site.terminal.JobPolicy()
					if active == enabled {
						t.Fatal("wrong initial grant")
					}
					update := model.PolicyChange{ExpectedVersion: current.Version, Mode: "observe", TTLSeconds: 900}
					if enabled {
						update.Mode = "adaptive"
						update.ChallengeEnabled = true
						update.NarrativeProfile = "ops-portal"
						update.SamplePercent = 100
					}
					site.management(t, "PUT", "/api/v1/nodes/"+deviceNode+"/policy", update, 200)
					site.sync(t)
					if site.terminal.JobsActive() != enabled || site.web.JobsActive() != enabled {
						t.Fatal("policy not applied to both endpoints")
					}
				}
				change(false)
				raw, err = read("opsctl preview " + b.Revision + " " + choice.ID)
				var exit *ssh.ExitError
				if !errors.As(err, &exit) || exit.ExitStatus() != 127 || len(raw) != 0 {
					t.Fatal("preview was not denied on the original connection")
				}
				var advanced int
				if err := site.center.Store.DB.QueryRowContext(ctx, "SELECT count(*) FROM events WHERE target IN (?,?)", job.Preview, job.Receipt).Scan(&advanced); err != nil || advanced != 0 {
					t.Fatal("denied task advanced", err)
				}
				change(true)
				for _, service := range services {
					if !bytes.Equal(before[service], get(service, 200)) {
						t.Fatal("withdrawal changed a projection", service)
					}
				}
				scenario, _, ok := strings.Cut(list.Object.Scenario, "@")
				if !ok || scenario == "" {
					t.Fatal("missing bound scenario")
				}
				if _, err := site.center.Store.RevokeScenarioAssignment(ctx, scenario, deviceNode, 1); err != nil {
					t.Fatal(err)
				}
				for _, service := range services {
					body := get(service, 404)
					if bytes.Contains(body, []byte(`"purchase"`)) || bytes.Contains(body, []byte(`"manifest_data"`)) {
						t.Fatal("revoked scenario exposed a business record", service)
					}
				}
				if after, record := history(); after != id || !bytes.Equal(record, original) {
					t.Fatal("previously authorized list evidence changed")
				}
				t.Logf("SSH exit=127 preview=0 receipt=0 prior_read=1 unchanged=%d after_withdrawal_404=%d", len(before), len(services))
			})
		})
	}
}
