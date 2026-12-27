package control

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/backup"
)

// Optional browser coverage against the actual embedded assets and API.
// Set SAHARA_UI_PYTHON to a Python environment with Playwright installed.
func TestHealthConsole(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON to run the local console browser test")
	}
	f := newControlFixture(t)
	f.server.Config.RetentionArchiveRequired = true
	f.server.Config.MaxEvents = 5
	if err := backup.RecordRehearsal(f.config.StateDir, f.config.AuditKey, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	_, err := f.server.Store.DB.Exec(`
 INSERT INTO sessions VALUES('s','n','k','peer','http',1,1,0,'state',0,'class','[]','dir','canary','[]','','');
 WITH RECURSIVE obs(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM obs WHERE n<4)
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response) SELECT printf('observation-%03d',n),'s',n,1,'demo','GET','[]','state',0,'{}' FROM obs;
 INSERT INTO connectors(id,label,url,secret,status,version,created,updated)
 VALUES('local','test','https://example.test/','synthetic','active',1,1,1);
 WITH RECURSIVE seed(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seed WHERE n<53)
 INSERT INTO notification_events(id,kind,payload,created) SELECT printf('event-%03d',n),'test','{}',1 FROM seed;
 INSERT INTO notification_deliveries(id,connector_id,event_id,status,next_attempt,created,updated)
 SELECT id,'local',id,'dead_letter',1,1,1 FROM notification_events;`)
	if err != nil {
		t.Fatal(err)
	}
	hub := httptest.NewServer(f.server.Handler)
	defer hub.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-B", "testdata/health_console.py")
	cmd.Stdin = strings.NewReader(hub.URL + "\n" + f.admin + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("console: %v\n%s", err, out)
	}
}
