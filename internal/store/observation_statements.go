package store

import (
	"context"
	"database/sql"
)

// Prepare on the DB so Tx.StmtContext can keep a compiled program on each
// writer connection. The paired writer has its own TEMP replication triggers.
type observationStatements struct {
	session     *sql.Stmt
	saveSession *sql.Stmt
	count       *sql.Stmt
	existing    *sql.Stmt
	event       *sql.Stmt
	request     *sql.Stmt
	evidence    *sql.Stmt
	risk        *sql.Stmt
}

func (value *Store) prepareObservations(ctx context.Context) error {
	statements := &value.observations
	for _, entry := range []struct {
		destination **sql.Stmt
		query       string
	}{
		{&statements.session, `SELECT id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,
      steps,state,score,classification,signals,cwd,canary,targets,correlation_key,key_scheme FROM sessions
      WHERE sensor_id=? AND session_key=?`},
		{&statements.saveSession, `INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,
      first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets,correlation_key,key_scheme)
      VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET
      last_seen=excluded.last_seen,steps=excluded.steps,state=excluded.state,score=excluded.score,
      classification=excluded.classification,signals=excluded.signals,cwd=excluded.cwd,targets=excluded.targets,
      correlation_key=CASE WHEN sessions.correlation_key='' THEN excluded.correlation_key ELSE sessions.correlation_key END,
      key_scheme=CASE WHEN sessions.key_scheme='' THEN excluded.key_scheme ELSE sessions.key_scheme END`},
		{&statements.count, "SELECT total FROM center_counts WHERE kind='total' AND name='events'"},
		{&statements.existing, `SELECT e.response,s.sensor_id,s.session_key,COALESCE(r.fingerprint,''),e.llm_done
      FROM events e JOIN sessions s ON s.id=e.session_id LEFT JOIN requests r ON r.event_id=e.id WHERE e.id=?`},
		{&statements.event, `INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response,llm_done,credential_id,placement_id)
      VALUES(?,?,?,?,?,?,?,?,?,?,0,?,?)`},
		{&statements.request, "INSERT INTO requests(event_id,fingerprint) VALUES(?,?)"},
		{&statements.evidence, "INSERT INTO event_evidence(event_id,node_id,sealed,source_ref) VALUES(?,?,?,?)"},
		{&statements.risk, "INSERT INTO event_risk(event_id,decision) VALUES(?,?)"},
	} {
		statement, err := value.DB.PrepareContext(ctx, entry.query)
		if err != nil {
			statements.close()
			return err
		}
		*entry.destination = statement
	}
	return nil
}

func (s *observationStatements) close() {
	for _, stmt := range []*sql.Stmt{s.session, s.saveSession, s.count, s.existing, s.event, s.request, s.evidence, s.risk} {
		if stmt != nil {
			stmt.Close()
		}
	}
}
