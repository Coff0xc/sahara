// Package bizsim implements bounded, synthetic workflows. Only compiled
// reducers may advance a record. Scene data never selects code to execute.
package bizsim

import (
	"maps"
	"slices"
)

type Command struct {
	VisibleTargets []string          `json:"-"` // Server-authorized list projection only.
	Resource       string            `json:"resource"`
	Action         string            `json:"action"`
	ID             string            `json:"id,omitempty"`
	RequestID      string            `json:"request_id,omitempty"`
	Revision       int               `json:"revision,omitempty"`
	Quantity       int               `json:"quantity,omitempty"`
	Fields         map[string]string `json:"fields,omitempty"`
}

type Record struct {
	Resource    string            `json:"resource"`
	ID          string            `json:"id"`
	State       string            `json:"state"`
	Revision    int               `json:"revision"`
	Quantity    int               `json:"quantity"`
	Fields      map[string]string `json:"fields,omitempty"`
	NextActions []string          `json:"next_actions"`
	Tick        int64             `json:"tick"`
	FlowVersion int               `json:"flow_version,omitempty"`
}

type Context struct {
	Scene     Scene
	Tick      int64
	Resource  string
	Records   []Record
	workspace *Workspace
}

func (ctx Context) Related(resource string) []Record {
	if ctx.workspace == nil {
		return nil
	}
	return ctx.workspace.Committed(resource)
}

type Event struct {
	Sequence int    `json:"sequence"`
	Action   string `json:"action"`
	Record   Record `json:"record"`
}

type Result struct {
	Progress          []LinkedProgress `json:"progress,omitempty"`
	Status            int              `json:"status"`
	Code              string           `json:"code"`
	Replayed          bool             `json:"replayed"`
	Resource          string           `json:"resource"`
	Tick              int64            `json:"tick"`
	Records           []Record         `json:"records,omitempty"`
	Record            *Record          `json:"record,omitempty"`
	History           []Event          `json:"history,omitempty"`
	ReceiptsRemaining int              `json:"receipts_remaining"`
	Simulated         bool             `json:"simulated"`
}

// Reducers are pure. They receive detached facts and return controlled fields,
// state, quantity and next actions, or a fixed business rejection code.
type Reducer func(Context, *Record, Command) (Record, string)
type Seeder func(Context) []Record

var reducers = make(map[string]Reducer)
var seeders = make(map[string]Seeder)
var views = make(map[string]func(Context) []Record)
var aliases = make(map[string]string)

// Register and RegisterSeed are for package init functions only.
func Register(resource string, fn Reducer) {
	if resource == "" || fn == nil || reducers[resource] != nil || aliases[resource] != "" {
		panic("bizsim: invalid or duplicate reducer")
	}
	reducers[resource] = fn
}

func RegisterSeed(resource string, fn Seeder) {
	if resource == "" || fn == nil || seeders[resource] != nil {
		panic("bizsim: invalid or duplicate seeder")
	}
	seeders[resource] = fn
}

func RegisterView(resource string, fn func(Context) []Record) {
	if resource == "" || fn == nil || views[resource] != nil {
		panic("bizsim: invalid or duplicate view")
	}
	views[resource] = fn
}

func RegisterAlias(alias, primary string) {
	if alias == "" || primary == "" || alias == primary || aliases[primary] != "" || reducers[alias] != nil || aliases[alias] != "" {
		panic("bizsim: invalid or duplicate alias")
	}
	aliases[alias] = primary
}

func Canonical(resource string) string {
	if primary := aliases[resource]; primary != "" {
		return primary
	}
	return resource
}

func Registered(resource string) bool {
	loadRecipes()
	return reducers[Canonical(resource)] != nil
}
func Resources() []string {
	loadRecipes()
	names := slices.AppendSeq(slices.Collect(maps.Keys(reducers)), maps.Keys(aliases))
	slices.Sort(names)
	return names
}

func (r Record) clone() Record {
	r.Fields = maps.Clone(r.Fields)
	r.NextActions = slices.Clone(r.NextActions)
	return r
}

func (r Result) Clone() Result {
	r.Progress = slices.Clone(r.Progress)
	if r.Record != nil {
		record := r.Record.clone()
		r.Record = &record
	}
	r.Records = slices.Clone(r.Records)
	for i := range r.Records {
		r.Records[i] = r.Records[i].clone()
	}
	r.History = slices.Clone(r.History)
	for i := range r.History {
		r.History[i].Record = r.History[i].Record.clone()
	}
	return r
}
