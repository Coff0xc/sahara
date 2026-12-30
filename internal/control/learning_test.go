package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/google/uuid"
)

const learningURL = "/api/v1/automation/learning"

// Use a temporary fixture with no sealed content or credentials.
func learningExamples(t *testing.T, f *controlFixture, lure bool) []string {
	t.Helper()
	sessions := []string{}
	now := time.Now().Unix() - 600
	err := f.server.Store.Write(t.Context(), func(tx *sql.Tx) error {
		exec := func(q string, args ...any) error { _, err := tx.Exec(q, args...); return err }
		for _, node := range []string{"lab-west", "lab-east"} {
			if err := exec(`INSERT INTO nodes(id,label,token_hash,persona_seed,version,created) VALUES(?,?,?,'demo',1,?)`, node, node, node, now); err != nil {
				return err
			}
		}
		for k := 0; k < 4; k++ {
			for i, transport := range []string{"http", "ssh", "redis"} {
				node := []string{"lab-west", "lab-east", "lab-east"}[i]
				session, event := uuid.NewString(), uuid.NewString()
				signals := []string{`["sensitive_path"]`, `["shell_probe"]`, `["planted_credential"]`}[i]
				sessions = append(sessions, session)
				at := now + int64(k*100+i*5)
				if err := exec(`INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
    VALUES(?,?,?,?,?,?,?,1,'observed',0,'unknown',?,'/','','[]')`, session, node+"-"+transport, session, "peer", transport, at, at, signals); err != nil {
					return err
				}
				if err := exec(`INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response) VALUES(?,?,1,?,'config','GET',?,'observed',0,'{}')`, event, session, at, signals); err != nil {
					return err
				}
				key := fmt.Sprintf("%032x", k+1)
				if lure {
					key = fmt.Sprintf("%032x", k*3+i+1)
					relation := "presented"
					if i == 0 {
						relation = "generated"
					}
					if err := exec("INSERT INTO credential_links VALUES(?,?,?,?,'derived_v1',?)", event, fmt.Sprint("lure-", k), "zone", fmt.Sprintf("%064x", k+1), relation); err != nil {
						return err
					}
				}
				if err := exec("INSERT INTO event_evidence VALUES(?,?,'fixture',?)", event, node, key); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return sessions
}

func TestLearningLifecycle(t *testing.T) {
	f := newControlFixture(t)
	sessions := learningExamples(t, f, false)
	config := map[string]any{"action": "configure", "expected": 0, "confirm": true, "config": learningConfig{Enabled: true, Minutes: 5}}
	automationRequest(t, f, "POST", learningURL, f.node, config, 401)
	automationRequest(t, f, "POST", learningURL, f.admin, config, 200)
	automationRequest(t, f, "POST", learningURL, f.admin, config, 409)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go f.server.learningLoop(ctx, done)
	for i := 0; i < 250 && f.server.learner.state.Load().Version == 1; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if err := f.server.initLearning(t.Context()); err != nil {
		t.Fatal(err)
	}
	var data struct{ Learning learningView }
	if err := json.Unmarshal(automationRequest(t, f, "GET", automationURL, f.admin, nil, 200), &data); err != nil {
		t.Fatal(err)
	}
	v := data.Learning
	if v.Version != 2 || len(v.Study.Patterns) != 1 || v.Matches != 4 || v.Next-v.Last != 300 || v.Nodes != 2 || v.Protocols != 3 || v.Sessions != 12 || len(v.Examples) != 1 {
		t.Fatalf("%+v", v)
	}
	detail := func(index int) string {
		return string(automationRequest(t, f, "GET", "/api/v1/sessions/"+sessions[index], f.admin, nil, 200))
	}
	if !strings.Contains(detail(0), sessions[2]) || !strings.Contains(detail(2), sessions[0]) {
		t.Fatal("missing cross-session links")
	}
	list := automationRequest(t, f, "GET", "/api/v1/sessions", f.admin, nil, 200)
	if strings.Count(string(list), `"learned_count":1`) != 12 {
		t.Fatal("missing labels")
	}
	if _, err := f.server.Store.DB.Exec("DELETE FROM events WHERE session_id=?", sessions[1]); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(detail(0), `"learned"`) {
		t.Fatal("orphan label")
	}
	automationRequest(t, f, "POST", learningURL, f.admin, map[string]any{"action": "scan", "expected": 2, "confirm": true}, 429)
	automationRequest(t, f, "POST", learningURL, f.admin, map[string]any{"action": "clear", "expected": 2, "confirm": true}, 200)
	if strings.Contains(detail(9), `"learned"`) || f.server.learner.state.Load().Config.Enabled {
		t.Fatal("clear failed")
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); !ok || err != nil {
		t.Fatal("invalid audit", err)
	}
}

func TestLearningLureAndSuppression(t *testing.T) {
	f := newControlFixture(t)
	learningExamples(t, f, true)
	s := f.server
	run := func(want int) {
		if err := s.learn(t.Context(), *s.learner.state.Load(), "scan"); err != nil {
			t.Fatal(err)
		}
		v, err := s.learningResults(t.Context(), nil)
		if err != nil || v.Matches != want || want > 0 && v.Study.Patterns[0].Link != "lure" {
			t.Fatal(err, v)
		}
	}
	run(4)
	if _, err := s.Store.DB.Exec("UPDATE credential_links SET scheme='per_node_fallback' WHERE credential_id='lure-1'"); err != nil {
		t.Fatal(err)
	}
	run(0)
	if _, err := s.Store.DB.Exec("UPDATE credential_links SET scheme='derived_v1'"); err != nil {
		t.Fatal(err)
	}
	run(4)
	if _, err := s.Store.DB.Exec("INSERT INTO source_rules VALUES(?,'shared_egress',1,1,?,0,1)", fmt.Sprintf("%032x", 1), time.Now().Unix()+300); err != nil {
		t.Fatal(err)
	}
	current, err := s.learningResults(t.Context(), nil)
	if err != nil || current.Matches != 3 {
		t.Fatal("suppressed occurrence visible", err)
	}
	run(0)
	if _, err := s.Store.DB.Exec("UPDATE source_rules SET revoked=1"); err != nil {
		t.Fatal(err)
	}
	run(4)
	if _, err := s.Store.DB.Exec("UPDATE nodes SET revoked=1 WHERE id='lab-west'"); err != nil {
		t.Fatal(err)
	}
	v, err := s.learningResults(t.Context(), nil)
	if err != nil || v.Matches != 0 {
		t.Fatal("revoked nodes visible", err)
	}
	run(0)
}

func TestLearningModelVeto(t *testing.T) {
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Messages []struct{ Content string } }
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Messages) != 2 {
			t.Error("bad body")
			return
		}
		data := body.Messages[1].Content
		if !strings.Contains(data, "shell_probe") || strings.Contains(data, "lab-east") || strings.Contains(data, "fixture") || strings.Contains(data, "0000000000") {
			t.Error("nonaggregate data")
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"[false]"},"finish_reason":"stop"}]}`)
	}))
	defer model.Close()
	f := newControlFixtureWithConfig(t, func(c *config.Config) { c.ReviewURL = model.URL + "/screen"; c.ReviewModel = "local" })
	learningExamples(t, f, false)
	automationRequest(t, f, "POST", learningURL, f.admin, map[string]any{"action": "configure", "expected": 0, "confirm": true, "config": learningConfig{Minutes: 15, AI: true}}, 200)
	automationRequest(t, f, "POST", learningURL, f.admin, map[string]any{"action": "scan", "expected": 1, "confirm": true}, 200)
	st := f.server.learner.state.Load()
	if st.Study.Held != 1 || len(st.Study.Patterns) > 0 || !st.Screened {
		t.Fatal(st)
	}
	assertStructuredModelAudit(t, f, 1, 1, 0, "pattern_screen", "success", "accepted")
}
