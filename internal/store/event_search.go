package store

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/agentmark"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/restore"
	"github.com/Coff0xc/sahara/internal/siem"
)

const EventScanLimit = 512

var (
	ErrEventFilter  = errors.New("invalid event search")
	searchNode      = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,31}$")
	searchEventID   = regexp.MustCompile("^(ssh-close-)?[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
	searchProtocols = []string{"http", "ssh", "mcp", "redis", "mysql", "ftp", "smtp", "unknown"}
	searchKinds     = []string{"interaction", "ssh_closed"}
	searchStates    = []string{"observed", "probing", "engaged", "canary", "closed", "unknown"}
	searchRisk      = []string{"low", "medium", "high", "unknown"}
	searchActions   = []string{"root", "login", "config", "robots", "status", "managed_decoy", "projects", "debug", "canary", "unknown",
		"ssh_login", "pwd", "ls", "cat_config", "cat_passwd", "cd_app", "cd_root", "id", "uname", "whoami", "help", "exit", "ssh_connection", "ai_api",
		job.Open, job.List, job.Preview, job.Submit, job.Receipt, restore.Tools, restore.Points, restore.Preview, restore.Apply, "connection_closed", "interaction_observed"}
	searchSignals = append(append(job.DecisionSignals(), agentmark.Codes()...), agentmark.Adapt, agentmark.Submit, agentmark.Restore, "sensitive_path", "sql_probe", "shell_probe", "scanner", "semantic_followup", "agent_trace",
		"instruction_override", "planted_credential", "unattributed_login", "unknown_key", "challenge_issued",
		"handoff_revoked", "handoff_expired", "handoff_already_redeemed", "handoff_receipt_reread", "handoff_malformed",
		job.EntryDisplay, job.EntryUnsampled, restore.Offered, restore.Selected, restore.Mismatch, restore.Previewed, restore.WriteAttempt)
)

type EventSearch struct {
	EventID   string     `json:"event_id,omitempty"`
	From      *time.Time `json:"from,omitempty"`
	Until     *time.Time `json:"until,omitempty"`
	Node      string     `json:"node_id,omitempty"`
	Protocol  string     `json:"protocol,omitempty"`
	Kind      string     `json:"kind,omitempty"`
	State     string     `json:"state,omitempty"`
	Risk      string     `json:"risk,omitempty"`
	Signal    string     `json:"signal,omitempty"`
	Action    string     `json:"action,omitempty"`
	Technique string     `json:"technique,omitempty"`
	Tactic    string     `json:"tactic,omitempty"`
	Keyword   string     `json:"keyword,omitempty"`
	Cursor    string     `json:"cursor,omitempty"`
	Limit     int        `json:"limit,omitempty"`
}

func (q EventSearch) valid() bool {
	if q.Limit < 1 || q.Limit > 100 || len(q.Cursor) > 512 ||
		q.EventID != "" && (q.Cursor != "" || !searchEventID.MatchString(q.EventID)) ||
		utf8.RuneCountInString(q.Keyword) > 128 || len(strings.Fields(q.Keyword)) > 8 ||
		strings.IndexFunc(q.Keyword, unicode.IsControl) >= 0 ||
		q.Node != "" && !searchNode.MatchString(q.Node) ||
		q.From != nil && q.Until != nil && !q.From.Before(*q.Until) {
		return false
	}
	if q.Technique != "" {
		item, known := model.TechniqueByID(q.Technique)
		if !known || q.Tactic != "" && q.Tactic != item.Tactic {
			return false
		}
	}
	return (q.Tactic == "" || model.KnownTactic(q.Tactic)) &&
		(q.Protocol == "" || slices.Contains(searchProtocols, q.Protocol)) &&
		(q.Kind == "" || slices.Contains(searchKinds, q.Kind)) &&
		(q.State == "" || slices.Contains(searchStates, q.State)) &&
		(q.Risk == "" || slices.Contains(searchRisk, q.Risk)) &&
		(q.Signal == "" || agentmark.Dynamic(q.Signal) || slices.Contains(searchSignals, q.Signal)) &&
		(q.Action == "" || slices.Contains(searchActions, q.Action))
}

// Only names of active filters are safe for audit. Never include a search
// term, filter value, query fingerprint or continuation token.
func (q EventSearch) FilterNames() []string {
	names := []string{}
	for name, enabled := range map[string]bool{
		"event_id":  q.EventID != "",
		"technique": q.Technique != "", "tactic": q.Tactic != "",
		"from": q.From != nil, "until": q.Until != nil, "node_id": q.Node != "", "protocol": q.Protocol != "", "kind": q.Kind != "",
		"state": q.State != "", "risk": q.Risk != "", "signal": q.Signal != "", "action": q.Action != "", "keyword": strings.TrimSpace(q.Keyword) != "",
	} {
		if enabled {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

type EventMatch struct {
	Sequence   int64     `json:"sequence"`
	ID         string    `json:"event_id"`
	Session    string    `json:"session_id,omitempty"`
	Created    time.Time `json:"received_at"`
	Kind       string    `json:"kind"`
	Node       string    `json:"node_id,omitempty"`
	NodeSource string    `json:"node_source,omitempty"`
	Protocol   string    `json:"protocol"`
	Action     string    `json:"action"`
	State      string    `json:"state"`
	Risk       string    `json:"risk"`
	Reason     string    `json:"risk_reason,omitempty"`
	Signals    []string  `json:"signals"`
	Techniques []string  `json:"techniques"`
}

type EventSearchPage struct {
	Items          []EventMatch      `json:"items"`
	Next           string            `json:"next_cursor,omitempty"`
	Scanned        int               `json:"scanned"`
	ScanLimit      int               `json:"scan_limit"`
	Missing        int64             `json:"unavailable_sequences"`
	HighWater      int64             `json:"high_watermark"`
	HasNewer       bool              `json:"has_newer"`
	Signals        []string          `json:"signal_options"`
	Actions        []string          `json:"action_options"`
	Techniques     []model.Technique `json:"technique_options"`
	MappingVersion string            `json:"mapping_version"`
	Catalog        string            `json:"catalog"`
}

type eventPosition struct {
	Stream string `json:"stream"`
	High   int64  `json:"high"`
	Upper  int64  `json:"upper"`
}

func (s *Store) signEventPosition(payload []byte, q EventSearch) []byte {
	q.Cursor = ""
	filter, _ := json.Marshal(q)
	mac := hmac.New(sha256.New, s.AuditKey)
	mac.Write([]byte("sahara/event-search/v2\x00" + model.TechniqueRules + "\x00" + model.TechniqueCatalog + "\x00"))
	mac.Write(filter)
	mac.Write([]byte{0})
	mac.Write(payload)
	return mac.Sum(nil)
}

func (s *Store) eventPosition(q EventSearch, stream string, high int64) (eventPosition, error) {
	if q.Cursor == "" {
		return eventPosition{Stream: stream, High: high, Upper: high}, nil
	}
	var pos eventPosition
	raw, err := base64.RawURLEncoding.Strict().DecodeString(q.Cursor)
	if err != nil || len(raw) <= sha256.Size {
		return pos, ErrSIEMCursor
	}
	split := len(raw) - sha256.Size
	if !hmac.Equal(raw[split:], s.signEventPosition(raw[:split], q)) ||
		json.Unmarshal(raw[:split], &pos) != nil || pos.Stream != stream ||
		pos.High > high || pos.Upper < 1 || pos.Upper >= pos.High {
		return pos, ErrSIEMCursor
	}
	return pos, nil
}

func (q EventSearch) matches(e EventMatch, terms []string) bool {
	if (q.From != nil && e.Created.Before(*q.From)) || (q.Until != nil && !e.Created.Before(*q.Until)) ||
		(q.Node != "" && e.Node != q.Node) || (q.Protocol != "" && e.Protocol != q.Protocol) ||
		(q.Kind != "" && e.Kind != q.Kind) || (q.State != "" && e.State != q.State) ||
		(q.Risk != "" && e.Risk != q.Risk) || (q.Action != "" && e.Action != q.Action) ||
		(q.Signal != "" && !slices.Contains(e.Signals, q.Signal)) {
		return false
	}
	if (q.Technique != "" || q.Tactic != "") && !slices.ContainsFunc(e.Techniques, func(id string) bool {
		info, known := model.TechniqueByID(id)
		return known && (q.Technique == "" || q.Technique == id) && (q.Tactic == "" || q.Tactic == info.Tactic)
	}) {
		return false
	}
	if len(terms) == 0 {
		return true
	}
	// Literal AND across allowlisted display metadata. No raw response,
	// address, credential identifier, source reference or evidence is read.
	fields := []string{e.ID, e.Session, e.Node, e.Protocol, e.Kind, e.Action, e.State, e.Risk, e.Reason, e.Created.Format(time.RFC3339Nano)}
	fields = append(fields, e.Signals...)
	for _, id := range e.Techniques {
		if info, known := model.TechniqueByID(id); known {
			fields = append(fields, id, info.Tactic, info.Label, info.TacticLabel)
		}
	}
	for _, code := range []string{e.Kind, e.Risk, e.State, e.Action} {
		if label := eventKeywords[code]; label != "" {
			fields = append(fields, label)
		}
	}
	text := strings.ToLower(strings.Join(fields, " "))
	for _, term := range terms {
		if !strings.Contains(text, term) {
			return false
		}
	}
	return true
}

var eventKeywords = map[string]string{
	"interaction": "交互事件", "ssh_closed": "连接结束", "closed": "已关闭", "low": "低风险", "medium": "中风险",
	"high": "高风险", "unknown": "未知", "observed": "初次访问", "probing": "持续探测", "engaged": "深入交互",
	"canary": "跟随诱饵", "config": "配置", "ssh_login": "登录", "login": "登录", "status": "状态", "debug": "诊断", "projects": "项目目录",
}

// Page the offset index before joining any detail tables. The additional
// offset is only a lookahead. Never expand a session or join its response.
const eventSearchFields = `
 SELECT o.sequence,o.kind,o.source_id,COALESCE(v.session_id,ssh.id,''),
 CASE WHEN o.kind='ssh_closed' THEN 'ssh' ELSE COALESCE(s.transport,'') END,
 COALESCE(v.target,'connection_closed'),COALESCE(v.created,l.created),
 CASE WHEN o.kind='ssh_closed' THEN 'closed' ELSE COALESCE(v.state,'unknown') END,
 CASE WHEN length(v.signals)<=4096 THEN v.signals ELSE '' END, COALESCE(v.method,''),
 CASE WHEN length(r.decision)<=4096 THEN r.decision ELSE '' END,
 COALESCE(c.node_id,p.node_id,n.id,''),
 CASE WHEN c.node_id IS NOT NULL THEN 'connection' WHEN p.node_id IS NOT NULL THEN 'evidence'
   WHEN n.id IS NOT NULL THEN 'sensor_name' ELSE '' END
 FROM `

const eventSearchJoins = `
 LEFT JOIN events v ON o.kind='interaction' AND v.id=o.source_id
 LEFT JOIN sessions s ON s.id=v.session_id
 LEFT JOIN event_risk r ON r.event_id=v.id
 LEFT JOIN event_evidence p ON p.event_id=v.id
 LEFT JOIN nodes n ON n.id=CASE WHEN substr(s.sensor_id,-5)='-http' THEN substr(s.sensor_id,1,length(s.sensor_id)-5)
     WHEN substr(s.sensor_id,-4)='-ssh' THEN substr(s.sensor_id,1,length(s.sensor_id)-4) END
 LEFT JOIN ssh_lifecycle l ON o.kind='ssh_closed' AND l.id=o.source_id AND l.stage='closed'
 LEFT JOIN ssh_connections c ON c.id=l.connection_id
 LEFT JOIN sessions ssh ON ssh.sensor_id=c.sensor_id AND ssh.session_key=c.session_key
 ORDER BY o.sequence DESC`

const eventSearchWindow = eventSearchFields + `(SELECT sequence,kind,source_id FROM siem_offsets WHERE sequence<=? ORDER BY sequence DESC LIMIT ?) o` + eventSearchJoins

// The existing unique (kind, source_id) index can locate a receipt even on
// a busy installation. Never infer gaps from an intentional one-ID lookup.
const eventSearchExact = eventSearchFields + `(SELECT sequence,kind,source_id FROM siem_offsets WHERE kind=? AND source_id=?) o` + eventSearchJoins

func readEventMatch(rows *sql.Rows) (EventMatch, error) {
	var record siem.Record
	var state, signals, method, decision, node, source string
	if err := rows.Scan(&record.Sequence, &record.Kind, &record.ID, &record.Session, &record.Protocol,
		&record.Action, &record.Created, &state, &signals, &method, &decision, &node, &source); err != nil {
		return EventMatch{}, err
	}
	if !slices.Contains(searchKinds, record.Kind) {
		return EventMatch{}, ErrSIEMCursor
	}
	if d, err := DecodeRisk(decision); err == nil {
		record.Decision = d
	}
	safe := siem.FromRecord(record, nil, nil)
	item := EventMatch{Sequence: record.Sequence, Kind: record.Kind, ID: safe.Event.ID, Session: safe.Sahara.SessionID,
		Created: safe.Timestamp, Protocol: safe.Network.Protocol, Action: safe.Event.Action, State: "unknown", Risk: "unknown", Signals: []string{}}
	if searchNode.MatchString(node) {
		item.Node, item.NodeSource = node, source
	}
	if slices.Contains(searchActions, record.Action) {
		item.Action = record.Action
	}
	if slices.Contains(searchStates, state) {
		item.State = state
	}
	if risk := safe.Sahara.Risk; risk != nil {
		item.Risk, item.Reason = risk.Level, risk.Reason
	}
	item.Techniques = []string{}
	var codes []string
	if len(signals) <= 4096 && json.Unmarshal([]byte(signals), &codes) == nil {
		for _, code := range codes {
			if (agentmark.Dynamic(code) || slices.Contains(searchSignals, code)) && !slices.Contains(item.Signals, code) {
				item.Signals = append(item.Signals, code)
			}
		}
		if record.Kind == "interaction" {
			item.Techniques = model.EventTechniques(record.Protocol, method, record.Action, item.Signals)
		}
	}
	return item, nil
}

func (s *Store) SearchEvents(ctx context.Context, q EventSearch) (EventSearchPage, error) {
	page := EventSearchPage{Items: []EventMatch{}, ScanLimit: EventScanLimit,
		Signals: slices.Clone(searchSignals), Actions: slices.Clone(searchActions),
		Techniques: model.Techniques(), MappingVersion: model.TechniqueRules, Catalog: model.TechniqueCatalog}
	if q.Limit == 0 {
		q.Limit = 25
	}
	q.EventID = strings.ToLower(q.EventID)
	q.Technique = strings.ToUpper(q.Technique)
	q.Tactic = strings.ToUpper(q.Tactic)
	if !q.valid() {
		return page, ErrEventFilter
	}
	q.Keyword = strings.Join(strings.Fields(strings.ToLower(q.Keyword)), " ")
	terms := strings.Fields(q.Keyword)
	err := s.Read(ctx, func(tx *sql.Tx) error {
		var stream string
		var high int64
		if err := tx.QueryRowContext(ctx, `SELECT uuid,COALESCE((SELECT seq FROM sqlite_sequence WHERE name='siem_offsets'),0)
            FROM siem_stream WHERE id=1`).Scan(&stream, &high); err != nil {
			return err
		}
		pos, err := s.eventPosition(q, stream, high)
		if err != nil {
			return err
		}
		page.HighWater, page.HasNewer = pos.High, high > pos.High
		if q.EventID != "" {
			page.ScanLimit = 1
			kind, id := "interaction", q.EventID
			if suffix, ok := strings.CutPrefix(id, "ssh-close-"); ok {
				kind, id = "ssh_closed", suffix
			}
			rows, err := tx.QueryContext(ctx, eventSearchExact, kind, id)
			if err != nil {
				return err
			}
			defer rows.Close()
			if rows.Next() {
				item, err := readEventMatch(rows)
				if err != nil {
					return err
				}
				page.Scanned = 1
				if item.ID != q.EventID || item.Sequence > high || rows.Next() {
					return ErrSIEMCursor
				}
				if q.matches(item, terms) {
					page.Items = append(page.Items, item)
				}
			}
			return rows.Err()
		}
		rows, err := tx.QueryContext(ctx, eventSearchWindow, pos.Upper, EventScanLimit+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		last := pos.Upper
		for rows.Next() {
			if page.Scanned == EventScanLimit || len(page.Items) == q.Limit {
				page.Missing = pos.Upper - last + 1 - int64(page.Scanned)
				pos.Upper = last - 1
				payload, _ := json.Marshal(pos)
				page.Next = base64.RawURLEncoding.EncodeToString(append(payload, s.signEventPosition(payload, q)...))
				return rows.Err()
			}
			item, err := readEventMatch(rows)
			if err != nil {
				return err
			}
			page.Scanned++
			last = item.Sequence
			if q.matches(item, terms) {
				page.Items = append(page.Items, item)
			}
		}
		page.Missing = pos.Upper - int64(page.Scanned)
		return rows.Err()
	})
	return page, err
}
