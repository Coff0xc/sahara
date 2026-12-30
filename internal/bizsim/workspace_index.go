package bizsim

import (
	"encoding/base64"
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

// Positions refer to the append-only receipts array (at most 4096). Resource
// heads retain first-touch order even when later revisions replace a row.
type resourceIndex struct {
	history []uint16
	latest  []uint16
	count   int
}

type requestPosition struct {
	at        uint16
	remaining uint8
}

// Each preview owns its tail and the one request shard and resource it
// changed. No locks or shared mutable maps are required between previews.
type workspaceIndex struct {
	requests  [64]map[string]requestPosition
	resources map[string]resourceIndex
	shipments []uint16
	records   int
	size      int
}

// Never mutate this value. The first append always forks its own maps.
var emptyWorkspaceIndex = &workspaceIndex{resources: make(map[string]resourceIndex)}

func (i *workspaceIndex) find(key string) (requestPosition, bool) {
	pos, ok := i.requests[key[0]&63][key]
	return pos, ok
}

func (r resourceIndex) locate(rows []*businessReceipt, id string) int {
	for j, pos := range r.latest {
		if rows[pos].Record.ID == id {
			return j
		}
	}
	return -1
}

func (i *workspaceIndex) remaining(resource string) int {
	return min(maxWorkspaceReceipts-i.size, maxBusinessReceipts-i.resources[resource].count)
}

// add is called only while constructing a private index or after copying
// its affected branches.
func (i *workspaceIndex) add(entry *businessReceipt, current int) {
	at := uint16(i.size)
	i.size++
	name := entry.resource()
	res := i.resources[name]
	res.count++
	if entry.Record != nil {
		res.history = append(res.history, at)
		if current < 0 {
			i.records++
			res.latest = append(res.latest, at)
		} else {
			res.latest[current] = at
		}
		if _, ok := productionLines[name]; ok && entry.Action == "ship" {
			i.shipments = append(i.shipments, at)
		}
	}
	i.resources[name] = res
	available := i.remaining(name)
	if name == "" {
		available = max(0, maxBusinessReceipts-i.size)
	}
	bucket := &i.requests[entry.Key[0]&63]
	if *bucket == nil {
		*bucket = make(map[string]requestPosition)
	}
	(*bucket)[entry.Key] = requestPosition{at, uint8(available)}
}

func (i *workspaceIndex) fork() *workspaceIndex {
	next := *i
	next.resources = maps.Clone(next.resources)
	next.shipments = slices.Clip(next.shipments)
	return &next
}

func (i *workspaceIndex) detachRows(name string) {
	res := i.resources[name]
	res.latest = slices.Clone(res.latest)
	res.history = slices.Clip(res.history)
	i.resources[name] = res
}

func (w *Workspace) appendReceipt(entry *businessReceipt, current int) {
	next := w.index.fork()
	if entry.Record != nil {
		next.detachRows(entry.resource())
	}
	shard := entry.Key[0] & 63
	next.requests[shard] = maps.Clone(next.requests[shard])
	next.add(entry, current)
	w.Receipts = append(slices.Clip(w.Receipts), entry)
	w.index = next
}

// Decoding into a previous preview must not reuse shared backing arrays
// (or a stale index). The index never participates in the wire format.
func (w *Workspace) UnmarshalJSON(data []byte) error {
	type wire Workspace
	var decoded wire
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*w = Workspace(decoded)
	return nil
}

var receiptEncoding = base64.RawURLEncoding.Strict()

func validDigest(encoded string) bool {
	if len(encoded) != 43 {
		return false
	}
	var raw [32]byte
	n, err := receiptEncoding.Decode(raw[:], []byte(encoded))
	return err == nil && n == len(raw)
}

// Restore validates the original facts and builds the disposable lookup
// tables in the same pass. Invalid snapshots never publish a partial index.
func (w *Workspace) Restore() bool { return w.RestoreTail(Workspace{}) }

// RestoreTail reuses a previously validated, immutable prefix. Only an
// append to the same receipt objects qualifies; a replacement snapshot
// must go through Restore. Clock values are always checked afresh.
func (w *Workspace) RestoreTail(prefix Workspace) bool {
	loadRecipes()
	w.index = nil
	if len(w.Receipts) > maxWorkspaceReceipts || len(w.Clocks) > maxBusinessClocks ||
		len(prefix.Receipts) > len(w.Receipts) || !slices.Equal(prefix.Receipts, w.Receipts[:len(prefix.Receipts)]) {
		return false
	}
	clocks := make(map[int]bool, len(w.Clocks))
	for _, clock := range w.Clocks {
		if clock.Version < 1 || clock.Version > 2147483647 || clock.Tick < 0 || clocks[clock.Version] {
			return false
		}
		clocks[clock.Version] = true
	}
	if len(w.Receipts) == 0 {
		w.index = emptyWorkspaceIndex
		return true
	}
	var idx *workspaceIndex
	var detached map[string]bool
	var shards [64]bool
	if prefix.index != nil && prefix.index.size == len(prefix.Receipts) {
		if len(prefix.Receipts) == len(w.Receipts) {
			w.index = prefix.index
			return true
		}
		idx = prefix.index.fork()
		detached = make(map[string]bool)
	} else {
		idx = &workspaceIndex{resources: make(map[string]resourceIndex)}
	}
	for _, entry := range w.Receipts[idx.size:] {
		if entry == nil || !validDigest(entry.Key) || !validDigest(entry.Digest) || entry.Tick < 0 || !validAction(entry.Code) {
			return false
		}
		if _, used := idx.find(entry.Key); used {
			return false
		}
		name := entry.resource()
		res := idx.resources[name]
		if res.count >= maxBusinessReceipts || (name != "" && reducers[name] == nil) {
			return false
		}
		row := entry.Record
		if detached != nil {
			shard := entry.Key[0] & 63
			if !shards[shard] {
				idx.requests[shard] = maps.Clone(idx.requests[shard])
				shards[shard] = true
			}
			if row != nil && !detached[name] {
				idx.detachRows(name)
				detached[name] = true
			}
		}
		if row == nil {
			// Pre-partition rejection receipts have no resource name.
			if entry.Action != "" || (entry.Status != 404 && entry.Status != 409) {
				return false
			}
			idx.add(entry, -1)
			continue
		}
		if entry.RejectedResource != "" || entry.Status != 200 || entry.Code != "ok" || entry.Tick != row.Tick ||
			!validAction(entry.Action) || entry.Action == "list" || entry.Action == "history" ||
			name == "" || !row.valid() {
			return false
		}
		current := res.locate(w.Receipts, row.ID)
		if current < 0 {
			if len(res.latest) >= maxBusinessRecords || idx.records >= maxWorkspaceRecords {
				return false
			}
			if entry.Action == "create" {
				if row.ID != businessID(idx.records+1) || row.Revision != 1 {
					return false
				}
			} else if strings.HasPrefix(row.ID, "BIZ-") || row.Revision < 2 {
				return false
			}
		} else {
			old := w.Receipts[res.latest[current]].Record
			if entry.Action == "create" || old.Revision+1 != row.Revision || row.FlowVersion != old.FlowVersion {
				return false
			}
		}
		idx.add(entry, current)
	}
	w.index = idx
	return true
}

func (w Workspace) Valid() bool { return w.Restore() }

func (w *Workspace) ensureIndex() bool {
	if w.index != nil && w.index.size == len(w.Receipts) {
		return true
	}
	return w.Restore()
}

// Committed returns detached facts only. It does not recurse into virtual
// arrivals or expose the journal, receipt keys or another workspace.
func (w Workspace) Committed(resource string) []Record {
	if !w.ensureIndex() {
		return nil
	}
	return w.latest(Canonical(resource))
}

func (w Workspace) latest(resource string) []Record {
	positions := w.index.resources[resource].latest
	records := make([]Record, 0, len(positions))
	for _, at := range positions {
		records = append(records, w.Receipts[at].Record.clone())
	}
	return records
}

func (w Workspace) outbound() []Record {
	rows := make([]businessReceipt, 0, len(w.index.shipments))
	for _, at := range w.index.shipments {
		rows = append(rows, *w.Receipts[at])
	}
	return outboundFreight(rows)
}
