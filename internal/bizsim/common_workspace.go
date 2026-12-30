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

// Leave space for all legacy order receipts, history and reservations in
// the same 256 KiB workspace. Each successful receipt is also one event and
// its record supersedes any earlier version. No unbounded secondary index.
const (
	maxBusinessReceipts   = 96
	maxBusinessRecords    = 32
	maxBusinessSeeds      = 16
	maxBusinessClocks     = 64
	maxBusinessRecordSize = 768
)

var (
	businessToken   = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,48}$`)
	businessRequest = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)
	businessAction  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,47}$`)
)

type businessReceipt struct {
	Key    string  `json:"k"`
	Digest string  `json:"d"`
	Action string  `json:"a,omitempty"`
	Status int     `json:"s"`
	Code   string  `json:"c"`
	Tick   int64   `json:"t"`
	Record *Record `json:"r,omitempty"`
}

type businessClock struct {
	Version int
	Tick    int64
}

// Workspace is an append-only value. Apply replaces slices without mutating
// previous snapshots, so callers can discard a preview if observation fails.
// The caller serializes access to one workspace.
type Workspace struct {
	Receipts []businessReceipt `json:"receipts,omitempty"`
	Clocks   []businessClock   `json:"clocks,omitempty"`
}

func (w Workspace) Empty() bool { return len(w.Receipts) == 0 && len(w.Clocks) == 0 }

func businessDigest(data []byte) string {
	digest := sha256.Sum256(data)
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

func validBusinessFields(fields map[string]string) bool {
	if len(fields) > 24 {
		return false
	}
	for key, value := range fields {
		if !businessToken.MatchString(key) || len(value) > 96 || !utf8.ValidString(value) || strings.ContainsAny(value, "\x00\r\n") {
			return false
		}
	}
	return true
}

func (c Command) valid() bool {
	if !Registered(c.Resource) || !businessAction.MatchString(c.Action) || !validBusinessFields(c.Fields) ||
		c.Quantity < 0 || c.Quantity > 1000000 {
		return false
	}
	if c.Action == "list" || c.Action == "history" {
		return c.ID == "" && c.RequestID == "" && c.Quantity == 0 && c.Revision == 0 && len(c.Fields) == 0
	}
	if !businessRequest.MatchString(c.RequestID) {
		return false
	}
	if c.Action == "create" {
		return c.ID == "" && c.Revision == 0
	}
	return businessToken.MatchString(c.ID) && c.Revision > 0 && c.Revision <= 2147483647
}

func (r Record) valid() bool {
	if !businessToken.MatchString(r.ID) || !businessToken.MatchString(r.State) || r.Tick < 0 ||
		r.Revision <= 0 || r.Revision > 2147483647 || r.Quantity < 0 || r.Quantity > 1000000 ||
		!validBusinessFields(r.Fields) || len(r.NextActions) > 12 {
		return false
	}
	for _, action := range r.NextActions {
		if !businessAction.MatchString(action) || action == "create" || action == "list" || action == "history" {
			return false
		}
	}
	data, err := json.Marshal(r)
	return err == nil && len(data) <= maxBusinessRecordSize
}

// Valid checks the bounded journal on restore. A workspace must never reuse
// a key or accept a discontinuous version chain after a restart.
func (w Workspace) Valid() bool {
	if len(w.Receipts) > maxBusinessReceipts || len(w.Clocks) > maxBusinessClocks {
		return false
	}
	clocks := make(map[int]bool)
	for _, clock := range w.Clocks {
		if clock.Version < 1 || clock.Version > 2147483647 || clock.Tick < 0 || clocks[clock.Version] {
			return false
		}
		clocks[clock.Version] = true
	}
	keys := make(map[string]bool)
	versions := make(map[[2]string]int)
	for _, receipt := range w.Receipts {
		for _, encoded := range []string{receipt.Key, receipt.Digest} {
			raw, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
			if err != nil || len(raw) != sha256.Size || len(encoded) != 43 {
				return false
			}
		}
		if keys[receipt.Key] || receipt.Tick < 0 || !businessAction.MatchString(receipt.Code) {
			return false
		}
		keys[receipt.Key] = true
		r := receipt.Record
		if r == nil {
			if receipt.Action != "" || (receipt.Status != 404 && receipt.Status != 409) {
				return false
			}
			continue
		}
		if receipt.Status != 200 || receipt.Code != "ok" || receipt.Tick != r.Tick ||
			!businessAction.MatchString(receipt.Action) || receipt.Action == "list" || receipt.Action == "history" ||
			reducers[r.Resource] == nil || !r.valid() {
			return false
		}
		key := [2]string{r.Resource, r.ID}
		previous := versions[key]
		if receipt.Action == "create" {
			if previous != 0 || r.ID != businessID(len(versions)+1) || r.Revision != 1 {
				return false
			}
		} else if previous != 0 || strings.HasPrefix(r.ID, "BIZ-") {
			if previous == 0 || previous+1 != r.Revision {
				return false
			}
		} else if r.Revision < 2 {
			return false
		}
		versions[key] = r.Revision
	}
	return len(versions) <= maxBusinessRecords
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
		for _, r := range outboundFreight(w.Receipts) {
			if _, exists := index[r.ID]; exists || !r.valid() {
				return 0, false
			}
			index[r.ID] = len(ctx.Records)
			ctx.Records = append(ctx.Records, r)
		}
	}
	if seed := seeders[ctx.Resource]; seed != nil && ctx.Scene.Version > 0 {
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
	touched := make(map[[2]string]bool)
	for _, receipt := range w.Receipts {
		r := receipt.Record
		if r == nil {
			continue
		}
		touched[[2]string{r.Resource, r.ID}] = true
		if r.Resource != ctx.Resource {
			continue
		}
		if i, ok := index[r.ID]; ok {
			ctx.Records[i] = r.clone()
		} else {
			index[r.ID] = len(ctx.Records)
			ctx.Records = append(ctx.Records, r.clone())
		}
	}
	return len(touched), projectBusiness(ctx)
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
			r.Revision != old.Revision || r.Tick != old.Tick || !r.valid() {
			return false
		}
	}
	ctx.Records = projected
	return true
}

func (w Workspace) history(resource string) []Event {
	var history []Event
	for _, receipt := range w.Receipts {
		if r := receipt.Record; r != nil && r.Resource == resource {
			history = append(history, Event{Sequence: len(history) + 1, Action: receipt.Action, Record: r.clone()})
		}
	}
	return history
}

func (w *Workspace) Apply(scene Scene, now time.Time, cmd Command) Result {
	result := Result{Simulated: true, ReceiptsRemaining: maxBusinessReceipts - len(w.Receipts), Status: 200, Code: "ok"}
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
	tick, clocks := w.clock(scene.Version, scene.Tick(now))
	result.Tick = tick
	var receipt businessReceipt
	if cmd.RequestID != "" {
		receipt.Key = businessDigest([]byte(cmd.RequestID))
		data, _ := json.Marshal(cmd)
		receipt.Digest = businessDigest(data)
		for i, old := range w.Receipts {
			if old.Key != receipt.Key {
				continue
			}
			if old.Digest != receipt.Digest {
				return fail(409, "request_conflict")
			}
			result.Status, result.Code, result.Tick = old.Status, old.Code, old.Tick
			result.Replayed, result.ReceiptsRemaining, result.Record = true, maxBusinessReceipts-i-1, old.Record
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
	ctx := Context{Resource: cmd.Resource, Scene: scene.Clone(), Tick: tick}
	count, ok := w.records(&ctx)
	if !ok {
		return fail(500, "invalid_projection")
	}
	if cmd.Action == "list" {
		result.Records = ctx.Records
		w.Clocks = clocks
		return result
	}
	remember := func(status int, code string) Result {
		receipt.Status, receipt.Code, receipt.Tick = status, code, tick
		w.Receipts = append(slices.Clip(w.Receipts), receipt)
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
	if count >= maxBusinessRecords && !slices.ContainsFunc(w.Receipts, func(entry businessReceipt) bool {
		return entry.Record != nil && entry.Record.Resource == cmd.Resource && entry.Record.ID == id
	}) {
		return fail(429, "record_limit")
	}
	cmd.Fields = maps.Clone(cmd.Fields)
	r, reason := reducers[cmd.Resource](ctx, current, cmd)
	if reason != "" {
		if !businessAction.MatchString(reason) {
			return fail(500, "invalid_projection")
		}
		if strings.HasPrefix(reason, "invalid_") {
			return fail(400, reason)
		}
		return remember(409, reason)
	}
	r.Resource, r.ID, r.Revision, r.Tick = cmd.Resource, id, cmd.Revision+1, tick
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
