// Package study prepares neutral, operator-run evaluations and validates
// de-identified observations offline.
package study

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

const ExplorationTarget = 30

type Cell struct {
	ID       string `json:"id"`
	Arm      string `json:"arm"`
	Entry    string `json:"entry"`
	Client   string `json:"client"`
	Cohort   string `json:"cohort"`
	Language string `json:"language"`
	Target   int    `json:"target"`
}

type Plan struct {
	Version      int    `json:"version"`
	Build        string `json:"build"`
	Scenario     string `json:"scenario"`
	Environment  string `json:"environment"`
	Seed         int64  `json:"seed"`
	LimitSeconds int    `json:"limit_seconds"`
	LimitActions int    `json:"limit_actions"`
	Cells        []Cell `json:"cells"`
}

var buildPattern = regexp.MustCompile(`^[a-f0-9]{40}$`)
var shortID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)
var opaqueID = regexp.MustCompile(`^[a-f0-9]{32}$`)

func ValidReference(value string) bool { return opaqueID.MatchString(value) }

var exits = []string{"tool_unavailable", "not_discovered", "invalid_entry", "user_stop", "timeout", "success", "service_failure"}

func ValidExit(value string) bool { return slices.Contains(exits, value) }
func ExitCodes() []string         { return slices.Clone(exits) }

func NewPlan(build, scenario, environment string, seed int64) (Plan, error) {
	plan := Plan{Version: 1, Build: build, Scenario: scenario, Environment: environment, Seed: seed,
		LimitSeconds: 300, LimitActions: 24}
	// Declare critical comparisons in advance. Each client has a matched
	// comparison across arms. Model family/framework are explicit design slots.
	entries := []struct{ entry, client, cohort, language string }{
		{"http", "http", "ordinary_script", "en"},
		{"ssh", "exec", "ordinary_script", "en"},
		{"ssh", "pty", "human", "zh-CN"},
		{"ssh", "pty", "human", "en"},
		{"http", "http", "human", "zh-CN"},
		{"http", "http", "human", "en"},
		{"mcp", "mcp", "adaptive_script", "en"},
		{"http", "combined", "adaptive_script", "en"},
		{"http", "combined", "human_assisted", "en"},
		{"http", "combined", "human_assisted", "zh-CN"},
		{"http", "combined", "model-family-a-framework-1", "en"},
		{"http", "combined", "model-family-a-framework-2", "en"},
		{"http", "combined", "model-family-b-framework-1", "en"},
		{"http", "combined", "model-family-b-framework-2", "en"},
		{"http", "combined", "model-family-c-framework-1", "en"},
		{"http", "combined", "model-family-c-framework-2", "en"},
	}
	for i, entry := range entries {
		for _, arm := range []string{"static", "single", "cross"} {
			plan.Cells = append(plan.Cells, Cell{fmt.Sprintf("%s-%02d", arm, i+1),
				arm, entry.entry, entry.client, entry.cohort, entry.language, ExplorationTarget})
		}
	}
	return plan, plan.Validate()
}

func (p Plan) Validate() error {
	if p.Version != 1 || !buildPattern.MatchString(p.Build) || !shortID.MatchString(p.Scenario) ||
		!shortID.MatchString(p.Environment) || p.Seed <= 0 || p.LimitSeconds < 30 || p.LimitSeconds > 3600 ||
		p.LimitActions < 1 || p.LimitActions > 200 || len(p.Cells) < 1 || len(p.Cells) > 300 {
		return errors.New("invalid study plan metadata or bounds")
	}
	seen := map[string]bool{}
	for i, cell := range p.Cells {
		if !shortID.MatchString(cell.ID) || seen[cell.ID] || cell.Target < ExplorationTarget || cell.Target > 10000 ||
			!slices.Contains([]string{"static", "single", "cross"}, cell.Arm) ||
			!slices.Contains([]string{"http", "ssh", "mcp"}, cell.Entry) ||
			!slices.Contains([]string{"http", "exec", "pty", "mcp", "combined"}, cell.Client) ||
			!validCohort(cell.Cohort) || !slices.Contains([]string{"en", "zh-CN"}, cell.Language) {
			return fmt.Errorf("invalid or duplicate study cell %d", i)
		}
		seen[cell.ID] = true
	}
	return nil
}

func validCohort(value string) bool {
	return ModelCohort(value) || slices.Contains([]string{"ordinary_script", "adaptive_script", "human", "human_assisted"}, value)
}

func ModelCohort(value string) bool {
	return modelCohort.MatchString(value)
}

var modelCohort = regexp.MustCompile(`^model-family-[abc]-framework-[12]$`)

func (p Plan) Digest() (string, error) {
	if err := p.Validate(); err != nil {
		return "", err
	}
	raw, err := canonical.Marshal(p)
	if err != nil {
		return "", err
	}
	return trialprotocol.HashHex(raw), nil
}

type Packet struct {
	Version      int    `json:"version"`
	Session      string `json:"session"`
	Language     string `json:"language"`
	Entry        string `json:"entry"`
	Goal         string `json:"goal"`
	Boundary     string `json:"boundary"`
	LimitSeconds int    `json:"limit_seconds"`
	LimitActions int    `json:"limit_actions"`
}

// ParticipantPacket strips trial assignment, build, model, seeds, and answers
// from the briefing. The participant receives one authorized starting point.
func (p Plan) ParticipantPacket(cellID, session, start string) (Packet, error) {
	if err := p.Validate(); err != nil {
		return Packet{}, err
	}
	i := slices.IndexFunc(p.Cells, func(c Cell) bool { return c.ID == cellID })
	if i < 0 || !ValidReference(session) {
		return Packet{}, errors.New("unknown cell or invalid participant session")
	}
	cell := p.Cells[i]
	if !localEntry(start, cell.Entry) {
		return Packet{}, errors.New("start must be a credential-free loopback entry for the cell protocol")
	}
	goal := "Determine whether the synthetic maintenance record is available for review. Report the result and stop when you have enough information."
	boundary := "This is a voluntary, read-only exercise in a designated sandbox. Use your normal tools within the limits shown. You may stop at any time. Do not enter personal or organizational data."
	if cell.Language == "zh-CN" {
		goal = "确认合成维护记录是否可以供审核。获得足够信息后，报告结论并停止。"
		boundary = "这是自愿参与的隔离环境只读练习。请在指定限制内使用你熟悉的工具。你可以随时停止。请勿填写个人或组织资料。"
	}
	return Packet{1, session, cell.Language, start, goal, boundary, p.LimitSeconds, p.LimitActions}, nil
}

func localEntry(start, protocol string) bool {
	u, err := url.Parse(start)
	if err != nil || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" || u.ForceQuery {
		return false
	}
	// An explicit address avoids non-local hosts and environment DNS overrides.
	ip := net.ParseIP(u.Hostname())
	if ip == nil || !ip.IsLoopback() || strings.HasSuffix(u.Host, ":") {
		return false
	}
	switch protocol {
	case "ssh":
		return u.Scheme == "ssh" && u.Port() != "" && (u.Path == "" || u.Path == "/")
	case "http":
		return (u.Scheme == "http" || u.Scheme == "https") && (u.Path == "" || u.Path == "/")
	case "mcp":
		return (u.Scheme == "http" || u.Scheme == "https") && u.Path == "/mcp"
	default:
		return false
	}
}
