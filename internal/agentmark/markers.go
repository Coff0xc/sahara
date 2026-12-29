// Package agentmark translates public HTTP indicators into fixed, passive
// observation codes. A match is neither identity nor proof of intent.
// Indicator sources and snapshot hashes: docs/agent-markers.zh-CN.md.
package agentmark

import (
	"net/url"
	"slices"
	"strings"
)

type signature struct {
	token  string
	family string
	exact  bool
}

var agents = []signature{
	{"artexverify", "artex", true}, {"artex", "artex", true},
	{"agentic-bug-hunter", "agentic_bug_hunter", false},
	{"antifox-", "antifox", false}, {"aria-x/", "aria_x", false},
	{"autopt/", "autopt", false}, {"blitzstrike", "blitzstrike", false},
	{"clearwing", "clearwing", false}, {"cybermes", "cybermes", false},
	{"cyberstrikeai", "cyberstrikeai", false}, {"decepticon", "decepticon", false},
	{"hexstrike", "hexstrike", false}, {"lazyown", "lazyown", false},
	{"neurosploit", "neurosploit", false}, {"numasec", "numasec", false},
	{"nyxstrike", "nyxstrike", false}, {"pentest-ai/", "pentest_ai", false}, {"pentest-ai-", "pentest_ai", false},
	{"pentest-harness/", "pentest_harness", false}, {"pentestcopilot", "pentestcopilot", false},
	{"pentesterflow", "pentesterflow", false}, {"pentestswarm", "pentestswarm", false},
	{"ptai-api-discovery/", "ptai_api_discovery", false}, {"redamon", "redamon", false},
	{"scopeweaver", "scopeweaver", false}, {"spa-api-recon", "spa_api_recon", false},
	{"vibe-pentest", "vibe_pentest", false}, {"xalgorix", "xalgorix", false},
}

var probes = []signature{
	{"artex_write_probe", "artex", false}, {"artx_persist_ok", "artex", false},
	{"artex_control_marker_zz9q", "artex", false}, {"artex-probe-", "artex", false},
	{"hexstrikexsstest123", "hexstrike", false},
	{"zzz-nonexistent", "unknown", false}, {"zzz_nonexistent", "unknown", false},
	{"notexist-xyz", "unknown", false}, {"osprobe_", "unknown", false},
}

const Header = "agent_header_artex"

var channels = func() map[string]string {
	m := map[string]string{Header: "header"}
	for _, a := range agents {
		m["agent_ua_"+a.family] = "ua"
	}
	for _, p := range probes {
		m["agent_probe_"+p.family] = "probe"
	}
	return m
}()

func Channel(code string) string {
	if Dynamic(code) {
		c, _, _ := strings.Cut(strings.TrimPrefix(code, "agent_feed_"), "_")
		return c
	}
	return channels[code]
}
func Known(code string) bool { return Channel(code) != "" }
func Codes() []string {
	out := make([]string, 0, len(channels))
	for code := range channels {
		out = append(out, code)
	}
	slices.Sort(out)
	return out
}

func word(c byte) bool { return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' }

func first(input string, entries []signature) string {
	for _, s := range entries {
		offset := 0
		for {
			i := strings.Index(input[offset:], s.token)
			if i < 0 {
				break
			}
			i += offset
			end := i + len(s.token)
			if (i == 0 || !word(input[i-1])) && (!s.exact || end == len(input) || !word(input[end])) {
				return s.family
			}
			offset = i + 1
		}
	}
	return ""
}

func bounded(s string) string { return s[:min(len(s), 8192)] }
func decoded(s string) string {
	raw := bounded(s)
	if v, err := url.QueryUnescape(raw); err == nil {
		return v
	}
	return raw
}

// Detect accepts a decoded URL path, raw query and optional encoded form.
// Retain at most one code per channel. Never return caller-controlled text.
func Detect(ua, path, query, form string, header bool) []string {
	var result []string
	if name := first(strings.ToLower(bounded(ua)), agents); name != "" {
		result = append(result, "agent_ua_"+name)
	}
	if header {
		result = append(result, Header)
	}
	if path != "" || query != "" || form != "" {
		input := strings.ToLower(bounded(path) + "\n" + decoded(query) + "\n" + decoded(form))
		if name := first(input, probes); name != "" {
			result = append(result, "agent_probe_"+name)
		}
	}
	return result
}
