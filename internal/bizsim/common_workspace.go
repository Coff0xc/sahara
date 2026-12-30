package bizsim

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Both the retained workspace and the slice returned by any one workflow
// are bounded. A successful receipt is also an event and its record
// supersedes any earlier version.
const (
	maxWorkspaceReceipts  = 4096
	maxWorkspaceRecords   = 1024
	maxBusinessReceipts   = 96
	maxBusinessRecords    = 32
	maxBusinessSeeds      = 16
	maxBusinessClocks     = 64
	maxBusinessRecordSize = 768
)

var businessToken = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,48}$`)

type businessReceipt struct {
	Key              string  `json:"k"`
	Digest           string  `json:"d"`
	Action           string  `json:"a,omitempty"`
	Status           int     `json:"s"`
	Code             string  `json:"c"`
	Tick             int64   `json:"t"`
	Record           *Record `json:"r,omitempty"`
	RejectedResource string  `json:"f,omitempty"`
}

func (r businessReceipt) resource() string {
	if r.Record != nil {
		return r.Record.Resource
	}
	return r.RejectedResource
}

type businessClock struct {
	Version int
	Tick    int64
}

// Workspace is an append-only value. Apply replaces slices without mutating
// previous snapshots, so callers can discard a preview if observation fails.
// The caller serializes access to one workspace.
type Workspace struct {
	index    *workspaceIndex
	Receipts []*businessReceipt `json:"receipts,omitempty"`
	Clocks   []businessClock    `json:"clocks,omitempty"`
}

func (w Workspace) Empty() bool { return len(w.Receipts) == 0 && len(w.Clocks) == 0 }

// IsZero keeps a read-only index from changing an omitzero snapshot.
func (w Workspace) IsZero() bool { return w.Empty() }

func businessDigest(data []byte) string {
	digest := sha256.Sum256(data)
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

func validToken(s string, maxLen int) bool {
	if s == "" || len(s) > maxLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

func validAction(s string) bool {
	if s == "" || len(s) > 48 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// Validate each field once. Return a conservative JSON size including
// delimiters. Uncommon escapes defer the final size check to encoding/json.
func businessFieldsSize(fields map[string]string) (int, bool) {
	if len(fields) > 24 {
		return 0, false
	}
	size := 0
	for key, value := range fields {
		if !validToken(key, 48) || len(value) > 96 || !utf8.ValidString(value) {
			return 0, false
		}
		size += len(key) + len(value) + 6
		for i := 0; i < len(value); i++ {
			c := value[i]
			if c == 0 || c == '\r' || c == '\n' {
				return 0, false
			}
			// 0xe2 includes the prefixes of U+2028 and U+2029.
			if c < 0x20 || c == '"' || c == '\\' || c == '<' || c == '>' || c == '&' || c == 0xe2 {
				size = maxBusinessRecordSize
			}
		}
	}
	return size, true
}

func (c Command) valid() bool {
	if _, valid := businessFieldsSize(c.Fields); !valid || !Registered(c.Resource) || !validAction(c.Action) ||
		c.Quantity < 0 || c.Quantity > 1000000 {
		return false
	}
	if c.Action == "list" || c.Action == "history" {
		return c.ID == "" && c.RequestID == "" && c.Quantity == 0 && c.Revision == 0 && len(c.Fields) == 0
	}
	if !validToken(c.RequestID, 64) {
		return false
	}
	if c.Action == "create" {
		return c.ID == "" && c.Revision == 0
	}
	return validToken(c.ID, 48) && c.Revision > 0 && c.Revision <= 2147483647
}

func (r Record) valid() bool {
	size, valid := businessFieldsSize(r.Fields)
	if r.FlowVersion < 0 || r.FlowVersion > 1 || !validToken(r.ID, 48) || !validToken(r.State, 48) || r.Tick < 0 ||
		r.Revision <= 0 || r.Revision > 2147483647 || r.Quantity < 0 || r.Quantity > 1000000 ||
		!valid || len(r.NextActions) > 12 {
		return false
	}
	for _, action := range r.NextActions {
		if !validAction(action) || action == "create" || action == "list" || action == "history" {
			return false
		}
		size += len(action) + 3
	}
	// 192 covers all fixed Record keys, delimiters, null actions and
	// maximum-width decimal values. Fall back at the boundary.
	if size+192+len(r.Resource)+len(r.ID)+len(r.State) <= maxBusinessRecordSize && validToken(r.Resource, 128) {
		return true
	}
	data, err := json.Marshal(r)
	return err == nil && len(data) <= maxBusinessRecordSize
}

func businessID(n int) string { return fmt.Sprintf("BIZ-%04d", n) }

func (w Workspace) clock(version int, tick int64) (int64, []businessClock) {
	if version == 0 {
		return 0, w.Clocks
	}
	for i, clock := range w.Clocks {
		if clock.Version == version {
			if clock.Tick >= tick {
				return clock.Tick, w.Clocks
			}
			clocks := slices.Clone(w.Clocks)
			clocks[i].Tick = tick
			return tick, clocks
		}
	}
	clocks := w.Clocks
	if len(clocks) == maxBusinessClocks {
		clocks = clocks[1:]
	}
	return tick, append(slices.Clip(clocks), businessClock{version, tick})
}

func (w Workspace) records(ctx *Context) (int, bool) {
	index := make(map[string]int)
	// Only this workspace's committed journal supplies outbound freight.
	// A saved freight revision below replaces its queued projection by ID.
	if ctx.Resource == "logistics-shipment-batches" {
		for _, r := range w.outbound() {
			if _, exists := index[r.ID]; exists || !r.valid() {
				return 0, false
			}
			index[r.ID] = len(ctx.Records)
			ctx.Records = append(ctx.Records, r)
		}
	}
	_, hasProfile := profiles[ctx.Resource]
	if seed := seeders[ctx.Resource]; seed != nil && (ctx.Scene.Version > 0 || hasProfile) {
		rows := seed(*ctx)
		if len(rows) > maxBusinessSeeds {
			return 0, false
		}
		for _, r := range rows {
			if _, used := index[r.ID]; used || strings.HasPrefix(r.ID, "BIZ-") || r.Tick > ctx.Tick {
				return 0, false
			}
			r.Resource = ctx.Resource
			if r.Revision == 0 {
				r.Revision = 1
			}
			if !r.valid() {
				return 0, false
			}
			index[r.ID] = len(ctx.Records)
			ctx.Records = append(ctx.Records, r.clone())
		}
	}
	if hasProfile && deriveRecords != nil && len(w.Receipts) != 0 && (len(deriveTargets) == 0 || deriveTargets[ctx.Resource]) {
		rows, ok := w.linkedRecords(*ctx)
		if !ok {
			return 0, false
		}
		for _, r := range rows {
			if _, exists := index[r.ID]; exists {
				return 0, false
			}
			index[r.ID] = len(ctx.Records)
			ctx.Records = append(ctx.Records, r.clone())
		}
	}
	for _, pos := range w.index.resources[ctx.Resource].latest {
		r := w.Receipts[pos].Record
		if i, ok := index[r.ID]; ok {
			ctx.Records[i] = r.clone()
		} else {
			index[r.ID] = len(ctx.Records)
			ctx.Records = append(ctx.Records, r.clone())
		}
	}
	return w.index.records, projectBusiness(ctx)
}

// A derived view may change availability hints but cannot invent a row,
// change an identity, or move a workflow to a different state.
func projectBusiness(ctx *Context) bool {
	view := views[ctx.Resource]
	if view == nil {
		return true
	}
	detached := *ctx
	detached.Records = slices.Clone(ctx.Records)
	projected := view(detached)
	if len(projected) != len(ctx.Records) {
		return false
	}
	for i, r := range projected {
		old := ctx.Records[i]
		if r.ID != old.ID || r.Resource != old.Resource || r.State != old.State || r.Quantity != old.Quantity ||
			r.FlowVersion != old.FlowVersion || r.Revision != old.Revision || r.Tick != old.Tick || !r.valid() {
			return false
		}
	}
	ctx.Records = projected
	return true
}

func (w Workspace) history(resource string) []Event {
	positions := w.index.resources[resource].history
	if len(positions) == 0 {
		return nil
	}
	history := make([]Event, 0, len(positions))
	for _, at := range positions {
		receipt := w.Receipts[at]
		history = append(history, Event{Sequence: len(history) + 1, Action: receipt.Action, Record: receipt.Record.clone()})
	}
	return history
}

func (w *Workspace) Apply(scene Scene, now time.Time, cmd Command) Result {
	result := Result{Simulated: true, Status: 200, Code: "ok"}
	fail := func(status int, code string) Result {
		result.Status, result.Code = status, code
		return result
	}
	if !cmd.valid() {
		return fail(400, "invalid_command")
	}
	result.Resource = cmd.Resource
	cmd.Resource = Canonical(cmd.Resource)
	if scene.Version != 0 || scene.Seed != 0 || scene.TickSeconds != 0 || scene.StartUnix != 0 || len(scene.Industries)+len(scene.Events) != 0 {
		if scene.Validate() != nil {
			return fail(400, "invalid_scene")
		}
	}
	if !w.ensureIndex() {
		return fail(500, "invalid_projection")
	}
	tick, clocks := w.clock(scene.Version, scene.Tick(now))
	result.Tick = tick
	var receipt businessReceipt
	result.ReceiptsRemaining = w.index.remaining(cmd.Resource)
	if cmd.RequestID != "" {
		receipt.Key = businessDigest([]byte(cmd.RequestID))
		data, _ := json.Marshal(cmd)
		receipt.Digest = businessDigest(data)
		if hit, ok := w.index.find(receipt.Key); ok {
			old := w.Receipts[hit.at]
			if old.Digest != receipt.Digest {
				return fail(409, "request_conflict")
			}
			result.Status, result.Code, result.Tick = old.Status, old.Code, old.Tick
			result.Replayed, result.ReceiptsRemaining, result.Record = true, int(hit.remaining), old.Record
			return result.Clone()
		}
		if result.ReceiptsRemaining == 0 {
			return fail(429, "receipt_limit")
		}
	}
	if cmd.Action == "history" {
		result.History = w.history(cmd.Resource)
		w.Clocks = clocks
		return result
	}
	ctx := Context{Resource: cmd.Resource, Scene: scene.Clone(), Tick: tick, workspace: w}
	count, ok := w.records(&ctx)
	if !ok {
		return fail(500, "invalid_projection")
	}
	if cmd.Action == "list" {
		result.Records = ctx.Records
		if len(cmd.VisibleTargets) > 0 {
			result.Progress = w.linkedProgress(ctx.Resource, cmd.VisibleTargets, ctx.Records)
		}
		w.Clocks = clocks
		return result
	}
	return w.change(ctx, cmd, count, clocks, receipt, result)
}

func (w *Workspace) change(ctx Context, cmd Command, count int, clocks []businessClock, receipt businessReceipt, result Result) Result {
	fail := func(status int, code string) Result {
		result.Status, result.Code = status, code
		return result
	}
	saved := -1
	remember := func(status int, code string) Result {
		receipt.Status, receipt.Code, receipt.Tick = status, code, ctx.Tick
		if receipt.Record == nil {
			receipt.RejectedResource = cmd.Resource
		}
		w.appendReceipt(&receipt, saved)
		w.Clocks = clocks
		result.ReceiptsRemaining--
		result.Record = receipt.Record
		return fail(status, code).Clone()
	}
	var current *Record
	id := businessID(count + 1)
	index := len(ctx.Records)
	if cmd.Action != "create" {
		index = slices.IndexFunc(ctx.Records, func(r Record) bool { return r.ID == cmd.ID })
		if index < 0 {
			return remember(404, "record_not_found")
		}
		row := ctx.Records[index].clone()
		if row.Revision != cmd.Revision {
			return remember(409, "revision_conflict")
		}
		if !slices.Contains(row.NextActions, cmd.Action) {
			return remember(409, "state_conflict")
		}
		id, current = row.ID, &row
	}
	local := w.index.resources[cmd.Resource]
	saved = local.locate(w.Receipts, id)
	if saved < 0 && (count >= maxWorkspaceRecords || len(local.latest) >= maxBusinessRecords) {
		return fail(429, "record_limit")
	}
	cmd.Fields = maps.Clone(cmd.Fields)
	r, reason := reducers[cmd.Resource](ctx, current, cmd)
	if reason != "" {
		if !validAction(reason) {
			return fail(500, "invalid_projection")
		}
		if strings.HasPrefix(reason, "invalid_") {
			return fail(400, reason)
		}
		return remember(409, reason)
	}
	r.Resource, r.ID, r.Revision, r.Tick = cmd.Resource, id, cmd.Revision+1, ctx.Tick
	if !r.valid() {
		return fail(500, "invalid_projection")
	}
	if current == nil {
		ctx.Records = append(ctx.Records, r)
	} else {
		ctx.Records[index] = r
	}
	if !projectBusiness(&ctx) {
		return fail(500, "invalid_projection")
	}
	updated := ctx.Records[index].clone()
	receipt.Record, receipt.Action = &updated, strings.Clone(cmd.Action)
	return remember(200, "ok")
}
