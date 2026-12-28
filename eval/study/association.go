package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"runtime"
	"runtime/debug"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/workflow"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

// The input and the separately authored labels are embedded in the measured
// binary. Neither algorithm receives the scenario name or truth label.
//
//go:embed testdata/association-input.json
var associationInputs []byte

//go:embed testdata/association-truth.json
var associationLabels []byte

type archiveInput struct {
	ID       string
	Sessions []struct{ ID, Protocol, Source string }
	Links    []struct{ From, To, State string }
	Variant  string
}
type archiveLabel struct{ Scenario, Truth string }
type archiveCase struct {
	key, left, right string
	events           []workflow.Event
	edges            []workflow.Edge
	missing          map[string]bool
	sources          map[string]string
}

func prepareAssociationCases(inputs, labels []byte) ([]archiveCase, map[string]archiveLabel, error) {
	var rows []archiveInput
	var truth map[string]archiveLabel
	bad := errors.New("incomplete or contradictory association fixture")
	if json.Unmarshal(inputs, &rows) != nil || json.Unmarshal(labels, &truth) != nil || len(rows) == 0 || len(rows) != len(truth) {
		return nil, nil, bad
	}
	seen := map[string]bool{}
	var cases []archiveCase
	for _, row := range rows {
		label := truth[row.ID]
		if row.ID == "" || seen[row.ID] || len(row.Sessions) < 2 || label.Scenario == "" ||
			!slices.Contains([]string{"linked", "separate", "unavailable"}, label.Truth) ||
			!slices.Contains([]string{"normal", "reverse", "partial", "omit-origin", "revoked"}, row.Variant) {
			return nil, nil, bad
		}
		seen[row.ID] = true
		c := archiveCase{key: row.ID, left: row.Sessions[0].ID, right: row.Sessions[len(row.Sessions)-1].ID, missing: map[string]bool{}, sources: map[string]string{}}
		indices := map[string]int{}
		for i, s := range row.Sessions {
			if _, ok := indices[s.ID]; ok || s.ID == "" || !slices.Contains([]string{"http", "ssh", "mcp"}, s.Protocol) {
				return nil, nil, bad
			}
			indices[s.ID] = i
			c.sources[s.ID] = s.Source
			e := workflow.Event{ID: "event-" + s.ID, Session: s.ID, Sequence: 1, Protocol: s.Protocol, Received: float64(i + 1), EvidenceSource: "event", Action: job.Open, Signals: []string{job.Offered}}
			if s.Protocol == "mcp" {
				e.Action = job.Receipt
				e.Signals = nil
			}
			c.events = append(c.events, e)
		}
		for _, link := range row.Links {
			from, ok1 := indices[link.From]
			to, ok2 := indices[link.To]
			if !ok1 || !ok2 || from == to {
				return nil, nil, bad
			}
			left, right := &c.events[from], &c.events[to]
			e := workflow.Edge{OriginSession: left.Session, OriginEvent: left.ID, Destination: right.Protocol, Association: link.State}
			issued, joined := job.SSHOffered, job.SSHJoined
			if right.Protocol == "mcp" {
				issued, joined = job.MCPOffered, job.MCPJoined
			}
			switch link.State {
			case "issued_only":
				if row.Variant == "revoked" {
					at := 1.5
					e.RevokedAt = &at
				}
			case "origin_missing":
				// The source-side proof was never retained.
				right.Signals = append(right.Signals, joined)
				continue
			case "verified_reference":
				e.DestinationEvent, e.DestinationSession = right.ID, right.Session
				right.Signals = append(right.Signals, joined)
			default:
				return nil, nil, bad
			}
			left.Signals = append(left.Signals, issued)
			c.edges = append(c.edges, e)
		}
		switch row.Variant {
		case "reverse":
			slices.Reverse(c.events)
		case "partial":
			c.missing[c.left] = true
		case "omit-origin":
			c.events = c.events[1:]
			delete(c.sources, c.left)
		}
		cases = append(cases, c)
	}
	return cases, truth, nil
}

// The baseline retrieves sessions sharing the same exact synthetic source
// within the archive window. It never sees the handoff edges.
func sourceDecision(c archiveCase) string {
	left, right := c.sources[c.left], c.sources[c.right]
	if left == "" || right == "" {
		return "unknown"
	}
	if left == right {
		return "linked"
	}
	return "separate"
}

func workflowDecision(c archiveCase) string {
	tasks := workflow.Build(c.events, c.edges, c.missing)
	var left, right string
	retained := 0
	for _, task := range tasks {
		retained += len(task.Events)
		if slices.Contains(task.Sessions, c.left) {
			left = task.ID
		}
		if slices.Contains(task.Sessions, c.right) {
			right = task.ID
		}
	}
	if retained != len(c.events) {
		return "failed"
	}
	if left == "" || right == "" {
		return "unknown"
	}
	if left == right {
		return "linked"
	}
	return "separate"
}

type associationScore struct {
	Applicable        int     `json:"applicable"`
	CorrectLinks      int     `json:"correct_links"`
	CorrectSeparation int     `json:"correct_separation"`
	WrongLinks        int     `json:"wrong_links"`
	Missed            int     `json:"missed_links"`
	Unknown           int     `json:"unknown"`
	UnknownPositive   int     `json:"unknown_positive"`
	Failed            int     `json:"failed"`
	NA                int     `json:"not_applicable"`
	CorrectFraction   float64 `json:"correct_fraction"`
	MedianNS          int64   `json:"median_batch_ns"`
	P95NS             int64   `json:"p95_batch_ns"`
	Sweeps            int     `json:"timed_sweeps"`
}

func (s *associationScore) record(truth, got string) {
	if truth == "unavailable" {
		s.NA++
		return
	}
	s.Applicable++
	switch {
	case got == "failed":
		s.Failed++
	case got == "unknown":
		s.Unknown++
		if truth == "linked" {
			s.UnknownPositive++
		}
	case got == "linked" && truth == "linked":
		s.CorrectLinks++
	case got == "linked":
		s.WrongLinks++
	case truth == "linked":
		s.Missed++
	default:
		s.CorrectSeparation++
	}
	s.CorrectFraction = float64(s.CorrectLinks+s.CorrectSeparation) / float64(s.Applicable)
}

func runAssociation(flags *flag.FlagSet, args []string, out *json.Encoder) error {
	repeat := flags.Int("rounds", 200, "number of alternating timing windows per arm, 10-10000")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *repeat < 10 || *repeat > 10000 {
		return errors.New("invalid association rounds")
	}
	cases, truth, err := prepareAssociationCases(associationInputs, associationLabels)
	if err != nil {
		return err
	}
	decisions := [2]func(archiveCase) string{sourceDecision, workflowDecision}
	var scores [2]associationScore
	rows := make([]map[string]string, len(cases))
	expected := [2][]string{make([]string, len(cases)), make([]string, len(cases))}
	for i, c := range cases {
		label := truth[c.key]
		for arm, decide := range decisions {
			expected[arm][i] = decide(c)
			scores[arm].record(label.Truth, expected[arm][i])
		}
		rows[i] = map[string]string{"id": c.key, "scenario": label.Scenario, "truth": label.Truth, "source": expected[0][i], "workflow": expected[1][i]}
	}
	// Time the complete in-memory decision sweep. Parsing, truth lookup,
	// warm-up, scoring, stability checks and report writing are excluded.
	var times [2][]int64
	got := make([]string, len(cases))
	for round := 0; round < *repeat; round++ {
		for first := 0; first < 2; first++ {
			arm := (first + round) % 2
			decide := decisions[arm]
			start := time.Now()
			// Accumulate enough sweeps to clear the host clock resolution.
			// Normalize each sample back to one full archive sweep.
			sweeps := 0
			var elapsed time.Duration
			for elapsed < 4*time.Millisecond {
				for n := 0; n < 8; n++ {
					for i, c := range cases {
						got[i] = decide(c)
					}
				}
				sweeps += 8
				elapsed = time.Since(start)
			}
			if !slices.Equal(got, expected[arm]) {
				return errors.New("association results differ across repetitions")
			}
			scores[arm].Sweeps += sweeps
			times[arm] = append(times[arm], elapsed.Nanoseconds()/int64(sweeps))
		}
	}
	for arm, sample := range times {
		slices.Sort(sample)
		scores[arm].MedianNS = sample[(len(sample)-1)/2]
		scores[arm].P95NS = sample[(95*len(sample)+99)/100-1]
	}
	path, err := os.Executable()
	if err != nil {
		return err
	}
	binary, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	build := map[string]string{"go": runtime.Version(), "platform": runtime.GOOS + "/" + runtime.GOARCH, "binary_sha256": trialprotocol.HashHex(binary)}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" || setting.Key == "vcs.modified" {
				build[setting.Key] = setting.Value
			}
		}
	}
	return out.Encode(map[string]any{"scope": "synthetic_offline_only", "version": "association-v1", "workflow_version": workflow.Version, "build": build, "rounds": *repeat, "input_sha256": trialprotocol.HashHex(associationInputs), "truth_sha256": trialprotocol.HashHex(associationLabels), "source": scores[0], "workflow": scores[1], "cases": rows})
}
